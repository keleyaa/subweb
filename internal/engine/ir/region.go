package ir

import "regexp"

var hkName = regexp.MustCompile(`(?i)🇭🇰|香港|深港|沪港|广港|京港|Hong\s*Kong|(^|[^A-Za-z])(?-i:HK|HKG)([^A-Za-z]|$)`)

// IsHKName keeps built-in group membership independent of flag decoration.
func IsHKName(name string) bool {
	return hkName.MatchString(name)
}
