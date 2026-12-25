// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"fmt"
	"strconv"
	"strings"
)

// scheme starts the address of a picture in a pack. No source or guide can
// give such an address: theirs are http or https.
const scheme = "pack:"

// Address names a picture in a pack as the logos' order, the checks and the
// picture cache name any other: by the pack's ID, the CRC of its content,
// and its path, so that it changes when the picture does.
func Address(pack int64, p Picture) string {
	return fmt.Sprintf("%s%d/%08x/%s", scheme, pack, p.CRC, p.Path)
}

// IsAddress reports whether an address names a picture in a pack.
func IsAddress(address string) bool { return strings.HasPrefix(address, scheme) }

// ParseAddress returns what an address names.
func ParseAddress(address string) (pack int64, crc uint32, path string, ok bool) {
	rest, ok := strings.CutPrefix(address, scheme)
	if !ok {
		return 0, 0, "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) != 3 || len(parts[1]) != 8 || parts[2] == "" {
		return 0, 0, "", false
	}
	pack, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || pack <= 0 {
		return 0, 0, "", false
	}
	sum, err := strconv.ParseUint(parts[1], 16, 32)
	if err != nil {
		return 0, 0, "", false
	}
	return pack, uint32(sum), parts[2], true
}
