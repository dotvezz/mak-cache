package mak

import (
	"context"
	"net/http"
	"strings"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
)

func WithAdminAPI(api *AdminAPI) func(o *options) {
	return func(o *options) {
		o.adminAPI = api
	}
}

type AdminAPI struct {
	getMetadata     func(ctx context.Context, key string) (md *cache.Metadata, found, _ bool)
	updateMetadata  func(ctx context.Context, key string, md *cache.Metadata) error
	getGroupData    func(ctx context.Context, origin, name string) (md *cache.GroupData, found bool)
	invalidateGroup func(ctx context.Context, origin, name string) error

	groupsEnabled bool
	cfg           *config.Config
}

func (a *AdminAPI) GetResource(ctx context.Context, r *http.Request) (md *cache.Metadata, found bool) {
	key := cache.NewKeygen(r, a.cfg).String()
	md, found, _ = a.getMetadata(ctx, key)
	return
}

func (a *AdminAPI) InvalidateResource(ctx context.Context, r *http.Request) (err error) {
	key := cache.NewKeygen(r, a.cfg).String()
	md, found, _ := a.getMetadata(ctx, key)
	if !found {
		return storage.ErrNotFound
	}
	md.NeedsRevalidation = true
	return a.updateMetadata(ctx, cache.NewKeygen(r, a.cfg).String(), md)
}

func originString(tls bool, host string) string {
	scheme := "http"
	if tls {
		scheme = "https"
	}
	return scheme + strings.ToLower(host)
}

// GetGroupData returns the data available for a given origin host and group name
func (a *AdminAPI) GetGroupData(ctx context.Context, tls bool, host, groupName string) (gd *cache.GroupData, found bool) {
	gd, found = a.getGroupData(ctx, originString(tls, host), groupName)
	return
}

// InvalidateGroup invalidates all resources matching a group for a given origin host and group name.
func (a *AdminAPI) InvalidateGroup(ctx context.Context, tls bool, host, groupName string) (err error) {
	_, found := a.getGroupData(ctx, originString(tls, host), groupName)
	if !found {
		return storage.ErrNotFound
	}

	return a.invalidateGroup(ctx, originString(tls, host), groupName)
}
