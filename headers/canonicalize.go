package headers

import (
	"net/http"
)

// CanonicalizeRequest mutates request headers to avoid semantically equivalent but literally different values which can
// increase cache key cardinality.
// This improves cache performance by reducing the memory footprint, as well as improving cache hit ratio.
func CanonicalizeRequest(hs http.Header) {
	if _, ok := hs["Accept"]; ok {
		h := Sorted{}
		h.FromHeaders(hs["Accept"])
		hs["Accept"] = []string{h.String()}
	}

	if _, ok := hs["Accept-Language"]; ok {
		h := Sorted{}
		h.FromHeaders(hs["Accept-Language"])
		hs["Accept-Language"] = []string{h.String()}
	}

	if _, ok := hs["Cache-Control"]; ok {
		h := Sorted{}
		h.FromHeaders(hs["Cache-Control"])
		hs["Cache-Control"] = []string{h.String()}
	}

	if _, ok := hs["Accept-Encoding"]; ok {
		h := AcceptEncoding{}
		h.FromHeaders(hs["Accept-Encoding"])
		hs["Accept-Encoding"] = []string{h.String()}
	}
}
