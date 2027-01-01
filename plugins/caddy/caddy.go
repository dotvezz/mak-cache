package caddy

import (
	"context"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/dustin/go-humanize"

	mak "github.com/dotvezz/mak-cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
)

var (
	_ caddy.Provisioner           = (*Handler)(nil)
	_ caddy.CleanerUpper          = (*Handler)(nil)
	_ caddyhttp.MiddlewareHandler = (*Handler)(nil)
	_ caddyfile.Unmarshaler       = (*Handler)(nil)
	//_ caddy.Validator             = (*Handler)(nil)
)

const (
	defaultKey    = "default"
	moduleName    = "mak_cache"
	moduleID      = "http.handlers.mak_cache"
	adminModuleID = "admin.api.mak_cache"
)

func init() {
	caddy.RegisterModule(Handler{})
	caddy.RegisterModule(AdminRouter{})

	httpcaddyfile.RegisterHandlerDirective(moduleName, parseCaddyfile)
	httpcaddyfile.RegisterGlobalOption(moduleName, registerGlobalOption)
	httpcaddyfile.RegisterDirectiveOrder(moduleName, httpcaddyfile.Before, "rewrite")
}

type Handler struct {
	Config           config.Config            `json:"config"`
	ConfigKey        string                   `json:"configKey"`
	PurgeMatcherSets caddyhttp.RawMatcherSets `json:"purgeMatcherSets,omitempty" caddy:"namespace=http.matchers"`

	middleware func(http.Handler) http.Handler
	logger     *slog.Logger
	adminAPI   mak.AdminAPI
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) (err error) {
	httpNext := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = next.ServeHTTP(w, r)
	})
	h.middleware(httpNext).ServeHTTP(w, r)
	return
}

func (h Handler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  moduleID,
		New: func() caddy.Module { return new(Handler) },
	}
}

func (h *Handler) Provision(ctx caddy.Context) (err error) {
	if h.ConfigKey == "" {
		h.ConfigKey = defaultKey
	}
	mods, err := ctx.LoadModule(h, "PurgeMatcherSets")
	if err != nil {
		return err
	}
	var matcherSets caddyhttp.MatcherSets
	err = matcherSets.FromInterface(mods)
	if err != nil {
		return err
	}
	for _, matcherSet := range matcherSets {
		h.Config.Purge.AllowFuncs = append(h.Config.Purge.AllowFuncs, matcherSet.MatchWithError)
	}
	h.middleware, err = mak.New(
		mak.WithConfig(h.Config),
		mak.WithConfigKey(h.ConfigKey),
		mak.WithPrometheusRegistrer(ctx.GetMetricsRegistry()),
		mak.WithAdminAPI(&h.adminAPI),
	)
	if err != nil {
		return err
	}
	registerAdminHandler(h.ConfigKey, h)
	context.AfterFunc(ctx, func() {
		unregisterAdminHandler(h.ConfigKey, h)
	})
	return nil
}

func (h *Handler) Cleanup() error {
	unregisterAdminHandler(h.ConfigKey, h)
	return nil
}

func (h *Handler) UnmarshalCaddyfile(disp *caddyfile.Dispenser) (err error) {
	c := &h.Config
	for disp.NextBlock(0) {
		key := disp.Val()
		switch key {
		case "headers":
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "override_origin_cache_control":
					c.Headers.OverrideOriginCacheControl, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "override_client_cache_control":
					c.Headers.OverrideClientCacheControl, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				default:
					return disp.Errf("unknown key configuration subkey %q", subKey)
				}
			}
		case "timing":
			if err := parseTimingConfig(disp, &c.Timing); err != nil {
				return err
			}
		case "status_timings", "status_timing":
			args := disp.RemainingArgs()
			if len(args) == 0 {
				return disp.Errf("expected at least one HTTP status code")
			}
			var statusCodes []int
			for _, arg := range args {
				code, err := strconv.Atoi(arg)
				if err != nil {
					return disp.Errf("invalid HTTP status code %q: %v", arg, err)
				}
				statusCodes = append(statusCodes, code)
			}
			var t config.StatusTimingConfig
			if err = parseStatusTimingConfig(disp, &t); err != nil {
				return err
			}
			if c.StatusTimings == nil {
				c.StatusTimings = make(map[int]config.StatusTimingConfig)
			}
			for _, code := range statusCodes {
				c.StatusTimings[code] = t
			}
		case "etag":
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "disable":
					c.ETag.Disable, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "crc32":
					c.ETag.CRC32, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "sha256":
					c.ETag.SHA256, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				default:
					return disp.Errf("unknown etag configuration subkey %q", subKey)
				}
			}
		case "key":
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "components":
					c.Key.Components = disp.RemainingArgs()
				case "strip_query_params":
					c.Key.StripQueryParams = disp.RemainingArgs()
				case "no_query_sort":
					c.Key.NoQuerySort, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "no_hash":
					c.Key.NoHash, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "fnv_hash":
					c.Key.FNVHash, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				default:
					return disp.Errf("unknown key configuration subkey %q", subKey)
				}
			}
		case "entry_storage", "entries", "storage":
			s, err := parseStorageConfig(disp)
			if err != nil {
				return err
			}
			c.Storage = append(c.Storage, s)
		case "metadata_storage", "metadata":
			s, err := parseStorageConfig(disp)
			if err != nil {
				return err
			}
			c.MetadataStorage = append(c.MetadataStorage, s)
		case "group_data_storage", "group_data":
			s, err := parseStorageConfig(disp)
			if err != nil {
				return err
			}
			c.GroupDataStorage = append(c.GroupDataStorage, s)
		case "cache_groups":
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "disable":
					c.Groups.Disable, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				default:
					return disp.Errf("unknown groups configuration subkey %q", subKey)
				}
			}
		case "refresh":
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "disable":
					c.Refresh.Disable, err = parseBoolArg(disp)
					if err != nil {
						return err
					}
				case "timeout":
					c.Refresh.Timeout, err = parseDurationArg(disp)
					if err != nil {
						return err
					}
				default:
					return disp.Errf("unknown refresh configuration subkey %q", subKey)
				}
			}
		case "purge", "allow_purge":
			c.Purge.Enable = true
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "disable":
					c.Purge.Enable = false
				case "allow_for":
					var matcherSetRaw caddy.ModuleMap
					matcherSetRaw, err = caddyhttp.ParseCaddyfileNestedMatcherSet(disp)
					if err != nil {
						return err
					}
					h.PurgeMatcherSets = append(h.PurgeMatcherSets, matcherSetRaw)
				default:
					return disp.Errf("unknown refresh configuration subkey %q", subKey)
				}
			}
		case "prometheus":
			args := disp.RemainingArgs()
			if len(args) > 1 {
				return disp.Errf("invalid prometheus arguments: %v", args)
			}
			if len(args) == 1 {
				c.Prometheus.Prefix = args[0]
			}
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "prefix":
					var prefix string
					if !disp.Args(&prefix) {
						return disp.ArgErr()
					}
					c.Prometheus.Prefix = prefix
				default:
					return disp.Errf("unknown prometheus configuration subkey %q", subKey)
				}
			}
		default:
			return disp.Errf("unknown configuration option %q", key)
		}
	}

	return nil
}

//func (h *Handler) Validate() error {
//	//TODO implement me
//	panic("implement me")
//}

// registerGlobalOption registers global options for the mak_cache directive.
func registerGlobalOption(d *caddyfile.Dispenser, existing any) (any, error) {
	d.Next() // Consume the directive name

	if existing == nil { // If configMap is nil, initialize it with a map
		existing = make(map[string]config.Config)
	}

	var (
		configMap map[string]config.Config
		ok        bool
	)

	if configMap, ok = existing.(map[string]config.Config); !ok {
		return nil, d.Errf("invalid configMap type")
	}

	var key string
	if !d.Args(&key) {
		key = defaultKey
	}

	h := Handler{}
	err := h.UnmarshalCaddyfile(d)
	configMap[key] = h.Config
	return configMap, err
}

// parseCaddyfile parses the mak_cache directive from Caddyfile.
func parseCaddyfile(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	hnd := new(Handler)
	h.Next() // consume directive name

	if !h.Args(&hnd.ConfigKey) {
		hnd.ConfigKey = defaultKey
	}

	existing := h.Option(moduleName)
	if existing != nil {
		if _, ok := existing.(map[string]config.Config); !ok {
			return nil, h.Errf("invalid global config type %T, expected %T", existing, map[string]config.Config{})
		}

		if global, ok := existing.(map[string]config.Config)[hnd.ConfigKey]; ok {
			hnd.Config = global

			// If we were able to load a global config, then we also want to share the storage providers across
			// directives which reference it, so we'll create map keys for the shared entry providers to use in
			// Provision
			storage.SharedStorageProviders[hnd.ConfigKey] = nil
			storage.SharedMetadataProviders[hnd.ConfigKey] = nil
			storage.SharedGroupDataProviders[hnd.ConfigKey] = nil
		}
	}

	err := hnd.UnmarshalCaddyfile(h.Dispenser)

	return hnd, err
}

// parseBoolArg parses a boolean argument from the caddyfile.
// If there are no args, it assumes the intended value is `true`.
func parseBoolArg(disp *caddyfile.Dispenser) (bool, error) {
	args := disp.RemainingArgs()
	if len(args) == 0 {
		return true, nil
	}
	if len(args) > 1 {
		return false, disp.Errf("invalid boolean value: %v", args)
	}
	switch args[0] {
	case "true", "yes", "on":
		return true, nil
	case "false", "no", "off":
		return false, nil
	default:
		return false, disp.Errf("invalid boolean value: %q", args[0])
	}
}

func parseDurationArg(disp *caddyfile.Dispenser) (time.Duration, error) {
	args := disp.RemainingArgs()
	if len(args) != 1 {
		return 0, disp.Errf("expected exactly one duration value, got %v", args)
	}
	d, err := time.ParseDuration(args[0])
	if err != nil {
		return 0, disp.Errf("invalid duration value %q: %v", args[0], err)
	}
	return d, nil
}

func parseStatusTimingConfig(disp *caddyfile.Dispenser, t *config.StatusTimingConfig) (err error) {
	args := disp.RemainingArgs()
	if len(args) > 0 {
		t.TTL, err = time.ParseDuration(args[0])
	}
	nesting := disp.Nesting()
	for disp.NextBlock(nesting) {
		subKey := disp.Val()
		switch subKey {
		case "ttl":
			t.TTL, err = parseDurationArg(disp)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func parseTimingConfig(disp *caddyfile.Dispenser, t *config.TimingConfig) (err error) {
	nesting := disp.Nesting()
	for disp.NextBlock(nesting) {
		subKey := disp.Val()
		switch subKey {
		case "ttl":
			t.TTL, err = parseDurationArg(disp)
			if err != nil {
				return err
			}
		case "max_stale":
			t.MaxStale, err = parseDurationArg(disp)
			if err != nil {
				return err
			}
		case "ttl_splay":
			t.TTLSplay, err = parseDurationArg(disp)
			if err != nil {
				return err
			}
		case "stale_if_error":
			t.StaleIfError, err = parseDurationArg(disp)
			if err != nil {
				return err
			}
		default:
			return disp.Errf("unknown timing configuration subkey %q", subKey)
		}
	}
	return nil
}

func parseStorageConfig(disp *caddyfile.Dispenser) (s config.StorageConfig, err error) {
	var valStr string
	args := disp.RemainingArgs()
	if len(args) < 1 || len(args) > 2 {
		return s, disp.Errf("expected one or two arguments for storage provider name, got %d: %v", len(args), args)
	}
	providerName := args[0]
	switch providerName {
	case "files":
		s.Files = &config.FilesConfig{}
		if len(args) == 1 {
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "storage_limit":
					if !disp.Args(&valStr) {
						return s, disp.ArgErr()
					}
					s.Files.StorageLimit, err = parseByteSize(valStr)
					if err != nil {
						return s, disp.Errf("invalid storage_limit value %q: %v", valStr, err)
					}
				case "directory":
					if !disp.Args(&valStr) {
						return s, disp.ArgErr()
					}
					s.Files.Directory = filepath.Clean(valStr)
				default:
					return s, disp.Errf("unknown files storage configuration subkey %q", subKey)
				}
			}
		} else {
			return s, disp.Errf("unexpected argument %q for storage provider %q", args[1], providerName)
		}
	case "otter", "in_memory":
		s.Otter = &config.OtterConfig{}
		if len(args) == 1 {
			nesting := disp.Nesting()
			for disp.NextBlock(nesting) {
				subKey := disp.Val()
				switch subKey {
				case "memory_limit":
					if !disp.Args(&valStr) {
						return s, disp.ArgErr()
					}
				default:
					return s, disp.Errf("unknown in_memory/otter storage configuration subkey %q", subKey)
				}
			}
		} else {
			valStr = args[1]
		}
		s.Otter.MemoryLimit, err = parseByteSize(valStr)
		if err != nil {
			return s, disp.Errf("invalid memory_limit value %q: %v", valStr, err)
		}
	case "valkey", "redis":
		s.Valkey = &config.ValkeyConfig{}
		if len(args) == 2 {
			s.Valkey.Address = args[1]
		}
		nesting := disp.Nesting()
		for disp.NextBlock(nesting) {
			subKey := disp.Val()
			switch subKey {
			case "address":
				if !disp.Args(&s.Valkey.Address) {
					return s, disp.ArgErr()
				}
			case "timeout":
				s.Valkey.Timeout, err = parseDurationArg(disp)
				if err != nil {
					return s, err
				}
			default:
				return s, disp.Errf("unknown valkey/redis storage configuration subkey %q", subKey)
			}
		}
	default:
		return s, disp.Errf("unknown storage provider %q", providerName)
	}
	return s, nil
}

func parseByteSize(s string) (uint64, error) {
	val, err := strconv.Atoi(s)
	if err != nil {
		var val2 uint64
		val2, err = humanize.ParseBytes(s)
		val = int(val2)
	}

	return uint64(val), err
}
