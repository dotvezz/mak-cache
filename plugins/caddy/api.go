package caddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/dotvezz/mak-cache/storage"
)

var (
	_ caddy.AdminRouter = (*AdminRouter)(nil)
	_ caddy.Provisioner = (*AdminRouter)(nil)

	adminHandlersMu sync.RWMutex
	adminHandlers   = make(map[string][]*Handler)
)

func registerAdminHandler(key string, h *Handler) {
	adminHandlersMu.Lock()
	defer adminHandlersMu.Unlock()
	if !slices.Contains(adminHandlers[key], h) {
		adminHandlers[key] = append(adminHandlers[key], h)
	}
}

func unregisterAdminHandler(key string, h *Handler) {
	adminHandlersMu.Lock()
	defer adminHandlersMu.Unlock()
	hs := slices.DeleteFunc(adminHandlers[key], func(candidate *Handler) bool {
		return candidate == h
	})
	if len(hs) == 0 {
		delete(adminHandlers, key)
	} else {
		adminHandlers[key] = hs
	}
}

func getAdminHandlers(key string) []*Handler {
	adminHandlersMu.RLock()
	defer adminHandlersMu.RUnlock()
	return slices.Clone(adminHandlers[key])
}

type AdminRouter struct {
	Logger *slog.Logger
}

func (AdminRouter) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  adminModuleID,
		New: func() caddy.Module { return new(AdminRouter) },
	}
}

func (a *AdminRouter) Provision(ctx caddy.Context) error {
	a.Logger = ctx.Slogger()
	return nil
}

// Routes mounts the admin endpoints for mak_cache.
func (a *AdminRouter) Routes() []caddy.AdminRoute {
	return []caddy.AdminRoute{
		{
			Pattern: "/mak_cache/{key}/{type}",
			Handler: caddy.AdminHandlerFunc(a.AdminAPI),
		},
	}
}

type resourceData struct {
	CacheGroups       []string  `json:"cache_groups"`
	Date              time.Time `json:"date"`
	Expires           time.Time `json:"expires"`
	EvictAt           time.Time `json:"evict"`
	NeedsRevalidation bool      `json:"needs_revalidation"`
}

type groupData struct {
	Name     string `json:"name"`
	Origin   string `json:"origin"`
	Revision int    `json:"revision"`
}

type invalidationResult struct {
	Success bool   `json:"success"`
	Summary string `json:"summary"`
}

func (a *AdminRouter) AdminAPI(w http.ResponseWriter, r *http.Request) (err error) {
	key := r.PathValue("key")
	handlers := getAdminHandlers(key)
	if len(handlers) == 0 {
		return replyWithError(http.StatusNotFound, "Not found", nil)
	}

	if !slices.Contains([]string{http.MethodGet, http.MethodDelete}, r.Method) {
		return replyWithError(http.StatusMethodNotAllowed, fmt.Sprintf("Method %s not allowed", r.Method), nil)
	}

	var resp any
	switch r.PathValue("type") {
	case "groups":
		if r.Method == http.MethodGet {
			resp, err = fanOutGet(handlers, func(h *Handler) (groupData, error) {
				return h.adminGetGroup(r.Context(), r.URL.Query())
			})
		} else if r.Method == http.MethodDelete {
			_, shared := storage.SharedGroupDataProviders[key]
			resp, err = fanOutInvalidate(handlers, shared, func(h *Handler) (invalidationResult, error) {
				return h.adminInvalidateGroup(r.Context(), r.URL.Query())
			})
		}
	case "resources":
		if r.Method == http.MethodGet {
			resp, err = fanOutGet(handlers, func(h *Handler) (resourceData, error) {
				return h.adminGetResource(r.Context(), r.URL.Query())
			})
		} else if r.Method == http.MethodDelete {
			_, shared := storage.SharedMetadataProviders[key]
			resp, err = fanOutInvalidate(handlers, shared, func(h *Handler) (invalidationResult, error) {
				return h.adminInvalidateResource(r.Context(), r.URL.Query())
			})
		}
	default:
		return replyWithError(http.StatusNotFound, "Not found", nil)
	}

	if err != nil {
		a.Logger.Error("mak_cache admin api",
			slog.String("error", err.Error()),
			slog.String("url", r.URL.Query().Get("url")))
		status := http.StatusInternalServerError
		if errors.Is(err, storage.ErrNotFound) {
			status = http.StatusNotFound
		}
		return replyWithError(status, "", err)
	}

	return replyWithData(w, resp)
}

func fanOutGet[T any](handlers []*Handler, fn func(*Handler) (T, error)) (T, error) {
	var (
		zero    T
		lastErr error
	)
	for _, h := range handlers {
		res, err := fn(h)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	return zero, lastErr
}

func fanOutInvalidate(handlers []*Handler, stopOnFirstSuccess bool, fn func(*Handler) (invalidationResult, error)) (invalidationResult, error) {
	var (
		matched    invalidationResult
		anySuccess bool
		lastErr    error
	)
	for _, h := range handlers {
		res, err := fn(h)
		if err == nil {
			matched = res
			anySuccess = true
			if stopOnFirstSuccess {
				return matched, nil
			}
			continue
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return invalidationResult{}, err
		}
		lastErr = err
	}
	if anySuccess {
		return matched, nil
	}
	return invalidationResult{}, lastErr
}

// queryToRequest converts a URL query string into an HTTP request, to calculate the key of a resource to invalidate
func queryToRequest(q url.Values) (r *http.Request, err error) {
	r = new(http.Request)

	for k := range q {
		switch k {
		case "url":
			r.URL, err = url.Parse(q.Get("url"))
			if err != nil {
				return nil, err
			}
		case "method":
			r.Method = q.Get("method")
		case "header":
			vs := q[k]
			r.Header = http.Header{}
			for _, v := range vs {
				kv := strings.SplitN(v, ":", 2)
				if len(kv) != 2 {
					continue
				}
				r.Header.Add(kv[0], kv[1])
			}
		}
	}

	return r, err
}

func replyWithError(status int, message string, err error) error {
	return caddy.APIError{
		HTTPStatus: status,
		Err:        err,
		Message:    message,
		Warnings:   nil,
	}
}

func replyWithData(w http.ResponseWriter, data any) error {
	w.WriteHeader(http.StatusOK)
	return json.NewEncoder(w).Encode(data)
}

func (h *Handler) adminGetResource(ctx context.Context, q url.Values) (resourceData, error) {
	rForKey, err := queryToRequest(q)
	if err != nil {
		return resourceData{}, fmt.Errorf("failed to get resource: %w", err)
	}

	md, found := h.adminAPI.GetResource(ctx, rForKey)
	if !found {
		return resourceData{}, storage.ErrNotFound
	}

	rd := resourceData{
		CacheGroups:       md.CacheGroups,
		Date:              md.Date,
		EvictAt:           md.EvictAt(),
		Expires:           md.Expires,
		NeedsRevalidation: md.NeedsRevalidation,
	}

	return rd, nil
}

func (h *Handler) adminGetGroup(ctx context.Context, q url.Values) (groupData, error) {
	tls, err := strconv.ParseBool(q.Get("tls"))
	if err != nil {
		return groupData{}, fmt.Errorf("failed to parse tls: %w", err)
	}
	host := q.Get("host")
	groupName := q.Get("name")

	g, found := h.adminAPI.GetGroupData(ctx, tls, host, groupName)
	if !found {
		return groupData{}, storage.ErrNotFound
	}

	gd := groupData{
		Name:     groupName,
		Origin:   g.Origin,
		Revision: int(g.Revision),
	}

	return gd, nil
}

func (h *Handler) adminInvalidateResource(ctx context.Context, q url.Values) (result invalidationResult, err error) {
	rForKey, err := queryToRequest(q)
	if err != nil {
		return result, fmt.Errorf("failed to get resource: %w", err)
	}
	err = h.adminAPI.InvalidateResource(ctx, rForKey)
	result.Success = err == nil
	if result.Success {
		result.Summary = "Resource marked invalid"
	}
	return result, err
}

func (h *Handler) adminInvalidateGroup(ctx context.Context, q url.Values) (result invalidationResult, err error) {
	tls, err := strconv.ParseBool(q.Get("tls"))
	if err != nil {
		return result, fmt.Errorf("failed to parse tls: %w", err)
	}
	host := q.Get("host")
	groupName := q.Get("name")

	err = h.adminAPI.InvalidateGroup(ctx, tls, host, groupName)
	result.Success = err == nil
	if result.Success {
		result.Summary = "Group revision incremented"
	}
	return result, err
}
