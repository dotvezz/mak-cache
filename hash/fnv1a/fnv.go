package fnv1a

import (
	"hash/fnv"
	"strconv"
)

func FNV1aHexString(s string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return strconv.FormatUint(h.Sum64(), 16)
}
