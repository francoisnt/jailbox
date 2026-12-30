// Package gitendpoint pins a Git operation to an already resolved address.
package gitendpoint

import (
	"crypto/rand"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Pin gives Git a fresh remote name and an exact rewrite for that name.
// Git applies the longest matching rewrite once. An explicit push URL also
// prevents pushInsteadOf from replacing it. Keep the key and value separate
// in the environment because an address can contain '='.
func Pin(env []string, address string) (string, []string, error) {
	const countKey = "GIT_CONFIG_COUNT="
	count := 0
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], countKey); ok {
			if value != "" {
				var err error
				count, err = strconv.Atoi(value)
				if err != nil || count < 0 || count > len(env) {
					return "", nil, errors.New("invalid Git config environment count")
				}
			}
			break
		}
	}
	name := "jailbox-address-" + rand.Text()
	entries := [][2]string{
		{"url." + address + ".insteadOf", name},
		{"remote." + name + ".url", name},
		{"remote." + name + ".pushurl", name},
	}
	pinned := append(slices.Clone(env), countKey+strconv.Itoa(count+len(entries)))
	for i, entry := range entries {
		index := strconv.Itoa(count + i)
		pinned = append(pinned, "GIT_CONFIG_KEY_"+index+"="+entry[0], "GIT_CONFIG_VALUE_"+index+"="+entry[1])
	}
	return name, pinned, nil
}
