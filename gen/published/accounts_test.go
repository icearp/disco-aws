package published_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/internal/plan"
)

// known is a list of known AWS accounts in the forms that the real one uses.
const known = `# Who owns an account

- name: 'Pets Inc'
  source: ['https://example.com/pets',
    'https://example.com/more']
  accounts: ['111122223333', "444455556666"]
- name: "Zoo's own"
  type: aws
  source: 'https://example.com/zoo'
  accounts: ['000000000000',]
- name: 'Gone'
  enabled: false
  accounts: ['111122223333']
`

// TestReadAccounts covers "The list of known AWS accounts" in the design.
func TestReadAccounts(t *testing.T) {
	t.Parallel()

	got, err := published.ReadAccounts([]byte(known))
	want := map[string]plan.Account{"111122223333": {Name: "Pets Inc"}, "444455556666": {Name: "Pets Inc"}, "000000000000": {Name: "Zoo's own", IsProvider: true}}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("ReadAccounts gave %+v and the error %v, want %+v", got, err, want)
	}
	for name, change := range map[string][2]string{
		"a line that it does not know":      {"  type: aws", "  kind: aws"},
		"a line before the first entry":     {"# Who", "  type: aws\n# Who"},
		"an entry without accounts":         {"  accounts: ['000000000000',]\n", ""},
		"an account that is too short":      {"'444455556666'", "'44445555666'"},
		"one account under two names":       {"'000000000000'", "'111122223333'"},
		"a name in a form it does not know": {"- name: 'Gone'", "- name: Gone"},
	} {
		text := strings.Replace(strings.ReplaceAll(known, `"444455556666"`, "'444455556666'"), change[0], change[1], 1)
		if got, err := published.ReadAccounts([]byte(text)); !errors.Is(err, published.ErrBadAccounts) || got != nil {
			t.Errorf("%s: ReadAccounts gave %+v and the error %v, want published.ErrBadAccounts", name, got, err)
		}
	}
	if _, err := published.ReadAccounts(nil); !errors.Is(err, published.ErrBadAccounts) {
		t.Errorf("ReadAccounts of nothing gave the error %v, want published.ErrBadAccounts", err)
	}
}
