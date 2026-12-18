// Package submeta validates subscription metadata from response headers and inline comments.
package submeta

import (
	"regexp"
	"strings"
)

var (
	userinfoPattern = regexp.MustCompile(`^[A-Za-z0-9_;,=+ \t.-]{1,256}$`)
	intervalPattern = regexp.MustCompile(`^[0-9]{1,8}$`)
)

// Userinfo returns a safe Subscription-Userinfo value or the empty string.
func Userinfo(v string) string {
	v = strings.Trim(v, " \t")
	if userinfoPattern.MatchString(v) {
		return v
	}
	return ""
}

// Interval returns a one-to-eight digit Profile-Update-Interval or the empty string.
func Interval(v string) string {
	v = strings.Trim(v, " \t")
	if intervalPattern.MatchString(v) {
		return v
	}
	return ""
}
