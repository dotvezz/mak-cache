package fnv1a

import "strconv"

const (
	offset64 = 14695981039346656037
	prime64  = 1099511628211
)

func FNV1aHexString(s string) string {
	var h uint64 = offset64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}

	return strconv.FormatUint(h, 16)
}
