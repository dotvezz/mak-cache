package mak

import (
	"net/http"
	"slices"
	"strings"

	"github.com/dotvezz/mak-cache/cache"

	sfv "github.com/dunglas/httpsfv"
)

func parseSFL(s []string) (ss []string) {
	l, err := sfv.UnmarshalList(s)
	if err != nil {
		return ss
	}

	for _, v := range l {
		switch i := v.(type) {
		case sfv.Item:
			switch v := i.Value.(type) {
			case string:
				ss = append(ss, v)
			}
		}
	}

	return ss
}

func (m *Middleware) getEntryGroupData(r *http.Request, e *cache.Entry) (gds []*cache.GroupData, ss []string) {
	ss = parseSFL(e.GetHeader("Cache-Groups"))
	slices.Sort(ss)

	gds = m.getGroupDataFromStrings(r, ss)

	return gds, ss
}

func (m *Middleware) getGroupDataFromStrings(r *http.Request, groups []string) (gds []*cache.GroupData) {
	gds = slices.Grow(gds, len(groups))
	for _, s := range groups {
		gd, _ := m.getOrInitializeGroupData(r.Context(), getOriginString(r), s)
		gds = append(gds, gd)
	}

	return gds
}

func getGroupsToInvalidate(h http.Header) (ss []string) {
	ss = parseSFL(h.Values("Cache-Group-Invalidation"))

	return ss
}

func getOriginString(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + strings.ToLower(r.Host)
}
