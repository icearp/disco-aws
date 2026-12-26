package published

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/icearp/disco-aws/internal/plan"
)

// ErrBadAccounts is the error of text that is no list of known AWS accounts which this package
// can read.
var ErrBadAccounts = errors.New("not a list of known AWS accounts that the generator can read")

// The lines that the list of known AWS accounts has. It is YAML, which Go's standard library
// does not read, and it uses only these forms.
var (
	nameLine     = regexp.MustCompile(`^- name:\s+(?:'([^']*)'|"([^"]*)")\s*$`)
	accountsLine = regexp.MustCompile(`^  accounts: \[\s*((?:['"][0-9]{12}['"]\s*,?\s*)+)\]\s*$`)
	account      = regexp.MustCompile(`[0-9]{12}`)
	providerLine = regexp.MustCompile(`^  type: ['"]?aws['"]?\s*$`)
	offLine      = regexp.MustCompile(`^  enabled: false\s*$`)

	// otherLine says nothing about whose account it is: a source and the lines that go on with
	// it, a date, a comment or an empty line.
	otherLine = regexp.MustCompile(`^(?:  source:|  deprecated_date:|  enabled: true\s*$|   +\S|  \]|\s*#|\s*$)`)
)

// entry is one owner in the list.
type entry struct {
	name       string
	accounts   []string
	isProvider bool
	isOff      bool
}

// ReadAccounts reads the list of known AWS accounts
// (https://github.com/fwdcloudsec/known_aws_accounts), and returns the accounts by their ID. It
// leaves out the entries that the list has switched off. It gives [ErrBadAccounts] for a line of
// a form that it does not know, because a guess could name a wrong owner.
func ReadAccounts(text []byte) (map[string]plan.Account, error) {
	entries, err := readEntries(text)
	if err != nil {
		return nil, err
	}
	accounts := map[string]plan.Account{}
	for _, one := range entries {
		if len(one.accounts) == 0 {
			return nil, fmt.Errorf("%w: %s has no accounts", ErrBadAccounts, one.name)
		}
		if one.isOff {
			continue
		}
		for _, id := range one.accounts {
			if other, twice := accounts[id]; twice {
				return nil, fmt.Errorf("%w: %s and %s have one account", ErrBadAccounts, other.Name, one.name)
			}
			accounts[id] = plan.Account{Name: one.name, IsProvider: one.isProvider}
		}
	}
	if len(accounts) == 0 {
		return nil, fmt.Errorf("%w: it has no account", ErrBadAccounts)
	}
	return accounts, nil
}

// readEntries reads the entries of the list.
func readEntries(text []byte) ([]entry, error) {
	var entries []entry
	for number, line := range strings.Split(string(text), "\n") {
		if name := nameLine.FindStringSubmatch(line); name != nil {
			entries = append(entries, entry{name: name[1] + name[2]})
			continue
		}
		known := otherLine.MatchString(line)
		if !known && len(entries) > 0 {
			known = entries[len(entries)-1].read(line)
		}
		if !known {
			return nil, fmt.Errorf("%w: line %d has a form that it does not know", ErrBadAccounts, number+1)
		}
	}
	return entries, nil
}

// read reads one line of the entry, and reports whether it knows its form.
func (e *entry) read(line string) bool {
	switch list := accountsLine.FindStringSubmatch(line); {
	case list != nil:
		e.accounts = append(e.accounts, account.FindAllString(list[1], -1)...)
	case providerLine.MatchString(line):
		e.isProvider = true
	case offLine.MatchString(line):
		e.isOff = true
	default:
		return false
	}
	return true
}
