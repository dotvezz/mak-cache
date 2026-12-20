package cache

import (
	"crypto/md5"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/hash/fnv1a"
	"github.com/dotvezz/mak-cache/headers"
)

type Keygen struct {
	cfg *config.Config

	req    *http.Request
	vary   []string
	groups []*GroupData

	memoized string
}

func NewKeygen(req *http.Request, cfg *config.Config) *Keygen {
	return &Keygen{
		cfg: cfg,
		req: req,
	}
}

func (k *Keygen) WithVary(vary []string) *Keygen {
	if !slices.Equal(vary, k.vary) {
		k.memoized = ""
		k.vary = vary
	}
	return k
}

func (k *Keygen) WithGroups(groups []*GroupData) *Keygen {
	if !slices.Equal(groups, k.groups) {
		k.memoized = ""
		k.groups = groups
	}
	return k
}

func (k *Keygen) String() string {
	if k.memoized != "" {
		return k.memoized
	}

	if k.req == nil || k.cfg == nil || k.req.URL == nil {
		return ""
	}

	cs := k.cfg.Key.ResolveComponents()
	sb := strings.Builder{}

	usedHeaders := make(map[string]struct{})

	for i := range cs {
		switch cs[i] {
		case "scheme":
			sb.WriteString(k.req.URL.Scheme)
		case "host":
			host, _, _ := strings.Cut(k.req.URL.Host, ":")
			sb.WriteString(strings.ToLower(host))
		case "port":
			sb.WriteString(afterDelim(k.req.URL.Host, ':'))
		case "path":
			sb.WriteString(k.req.URL.Path)
		case "method":
			sb.WriteString(k.req.Method)
		case "query":
			sb.WriteString(buildQueryString(k.req, k.cfg.Key))
		default:
			c := strings.SplitN(cs[i], ".", 2)
			if len(c) < 2 {
				continue
			}
			switch c[0] {
			case "header":
				hk := http.CanonicalHeaderKey(c[1])
				h := headers.Generic{}
				h.FromHeaders(k.req.Header[hk])
				sb.WriteString(hk)
				sb.WriteString("=")
				sb.WriteString(h.String())
				usedHeaders[hk] = struct{}{}
			case "query":
				key := c[1]
				v := k.req.URL.Query().Get(key)
				sb.WriteString(key)
				sb.WriteString("=")
				sb.WriteString(v)
			}
		}
	}

	if len(k.vary) > 0 {
		for i := range k.vary {
			hk := http.CanonicalHeaderKey(k.vary[i])
			if _, ok := usedHeaders[hk]; !ok {
				h := headers.Generic{}
				h.FromHeaders(k.req.Header[hk])
				sb.WriteString(hk)
				sb.WriteString("=")
				sb.WriteString(h.String())
			}
		}
	}

	if len(k.groups) > 0 {
		for i := range k.groups {
			sb.WriteString(k.groups[i].Name)
			sb.WriteString("=")
			sb.WriteString(strconv.Itoa(int(k.groups[i].Revision)))
		}
	}

	switch {
	case k.cfg.Key.NoHash:
		k.memoized = sb.String()
	case k.cfg.Key.FNVHash:
		k.memoized = fnv1a.FNV1aHexString(sb.String())
	default:
		hash := md5.Sum([]byte(sb.String()))
		k.memoized = hex.EncodeToString(hash[:])
	}
	return k.memoized
}

func afterDelim(s string, delim byte) string {
	if i := strings.IndexByte(s, delim); i != -1 {
		return s[i+1:]
	}
	return ""
}

func buildQueryString(r *http.Request, cfg config.CacheKeyConfig) string {
	if cfg.NoQuerySort {
		return buildUnsortedQueryString(r, cfg)
	}

	var qs url.Values
	if r.URL.RawQuery != "" {
		qs = r.URL.Query()
	}
	for i := range cfg.StripQueryParams {
		qs.Del(cfg.StripQueryParams[i])
	}

	return qs.Encode()
}

func buildUnsortedQueryString(r *http.Request, cfg config.CacheKeyConfig) string {
	q := r.URL.RawQuery
	q = strings.TrimLeft(q, "?")
	if q == "" {
		return ""
	}
	qs := strings.Split(q, "&")

	sb := strings.Builder{}

	for i := range qs {
		parts := strings.Split(qs[i], "=")
		if len(parts) < 1 {
			continue
		}
		key, err := url.QueryUnescape(parts[0])
		if err != nil || len(key) == 0 {
			continue
		}

		if slices.Contains(cfg.StripQueryParams, key) {
			continue
		}

		if len(parts) < 2 {
			sb.WriteString(key + "=")
		} else {
			value, err := url.QueryUnescape(parts[1])
			if err != nil {
				sb.WriteString(key + "=")
			} else {
				sb.WriteString(key + "=" + value)
			}
		}
	}

	return sb.String()
}
