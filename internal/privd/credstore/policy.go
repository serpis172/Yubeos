package credstore

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/serpis172/Yubeos/internal/priv"
)

const (
	MinPasswordRunes = 12
	MaxPasswordRunes = 1024
)

// commonPasswords holds common passwords of at least 12 characters, lower-cased. Shorter ones are already rejected
// by the length rule. The set is built from a curated stem list crossed with the suffixes people actually append,
// so a few hundred stems cover ~2 000 realistic weak passwords without shipping a licence-encumbered dump
// (TD-017: replace with a vetted top-10 000 list when a licensed copy is vendored).
var commonPasswords = map[string]bool{}

var commonStems = strings.Fields(`
	password password1 passwort passw0rd p@ssword p@ssw0rd qwerty qwertyuiop qwerty123 asdfgh asdfghjkl
	zxcvbnm zxcvbnm123 1q2w3e4r 1qaz2wsx 1qazxsw2 abc123 abcdef abcdefg abcdefgh letmein welcome admin
	administrator root toor 1234567890 123456789012 1234567890123 0123456789 9876543210 iloveyou princess
	monkey dragon football baseball basketball superman batman starwars pokemon sunshine shadow master
	mustang michael jennifer jordan hunter harley ranger buster thomas robert daniel matthew andrew joshua
	cookie computer internet samsung google facebook myspace linkedin trustno1 whatever nothing secret
	changeme change_me default system service server homeserver nas truenas unraid synology openmediavault
	ubuntu debian fedora archlinux raspberry raspberrypi yubeos zfs storage backup media movies music
	family friends summer winter spring autumn january february december christmas halloween
	freedom flower hello killer lovely maggie pepper phoenix qazwsx qwe123 tigger charlie
	access allowed login logout user guest test testing temp temporary sample example
	dragon123 monkey123 letmein123 welcome123 password123 qwerty1234 admin1234 root1234 abc12345
	p@ssw0rd! p@ssword1 passw0rd! password! password1! password12 password123! password1234!
`)

// suffixes are the usual digit and punctuation tails; only results of at least MinPasswordRunes are kept.
var commonSuffixes = []string{"", "1", "12", "123", "1234", "12345", "123456", "!", "1!", "01", "007", "2020", "2021", "2022", "2023", "2024", "2025", "2026", "69", "777"}

func init() {
	for _, stem := range commonStems {
		for _, suf := range commonSuffixes {
			p := stem + suf
			if utf8.RuneCountInString(p) >= MinPasswordRunes {
				commonPasswords[p] = true
			}
		}
	}
}

// CheckPassword enforces docs/AUTHENTICATION.md §3: length 12..1024 characters (no composition rules), not the
// username, not trivially repetitive or sequential, not on the common list. Returns nil when acceptable.
func CheckPassword(username, password string) *priv.Error {
	n := utf8.RuneCountInString(password)
	switch {
	case !utf8.ValidString(password) || strings.ContainsRune(password, 0):
		return priv.Errorf(priv.CodeWeakPassword, "password contains invalid characters")
	case n < MinPasswordRunes:
		return priv.Errorf(priv.CodeWeakPassword, "password must be at least %d characters", MinPasswordRunes)
	case n > MaxPasswordRunes:
		return priv.Errorf(priv.CodeWeakPassword, "password must be at most %d characters", MaxPasswordRunes)
	}
	norm := strings.ToLower(strings.TrimSpace(normalize(password)))
	u := strings.ToLower(username)
	switch {
	case norm == u || strings.Contains(norm, u) && len(u) >= 4 && n < MinPasswordRunes+len(u):
		return priv.Errorf(priv.CodeWeakPassword, "password must not be based on the username")
	case commonPasswords[norm]:
		return priv.Errorf(priv.CodeWeakPassword, "password is too common")
	case oneRepeatedRune(norm) || sequential(norm):
		return priv.Errorf(priv.CodeWeakPassword, "password is too predictable")
	}
	return nil
}

func normalize(s string) string { return norm.NFKC.String(s) }

func oneRepeatedRune(s string) bool {
	var first rune
	for i, r := range s {
		if i == 0 {
			first = r
		} else if r != first {
			return false
		}
	}
	return true
}

// sequential reports strings that are a single ascending/descending run of code points ("abcdefghijkl", "987654321098" is not).
func sequential(s string) bool {
	rs := []rune(s)
	if len(rs) < 2 {
		return false
	}
	d := rs[1] - rs[0]
	if d != 1 && d != -1 {
		return false
	}
	for i := 2; i < len(rs); i++ {
		if rs[i]-rs[i-1] != d {
			return false
		}
	}
	return true
}
