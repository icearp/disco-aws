package aws

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"slices"

	"github.com/icearp/disco/plugin"
)

// maxPolicy is the number of characters, without white space, that a customer managed policy of
// IAM can have.
const maxPolicy = 6144

// policy is an IAM policy document.
type policy struct {
	Version   string      `json:"Version"`
	Statement []statement `json:"Statement"`
}

type statement struct {
	Effect   string   `json:"Effect"`
	Action   []string `json:"Action"`
	Resource string   `json:"Resource"`
}

// actionsOf returns every action that a scan of some parts of a catalog needs, in the order of
// the names. A session needs two of its own, to find the account's name and its Regions. AWS lets
// every identity ask who it is.
func actionsOf(catalogs ...[]plugin.Collector) []string {
	actions := []string{"account:GetAccountInformation", "account:ListRegions"}
	for _, collector := range slices.Concat(catalogs...) {
		actions = append(actions, collector.Permissions...)
	}
	slices.Sort(actions)
	return slices.Compact(actions)
}

// policies returns the policy documents that allow some actions, as few as IAM's limit on the
// size of one gives when they are filled in order.
func policies(actions []string) []string {
	var documents []string
	for len(actions) > 0 {
		count := len(actions)
		for len(document(actions[:count])) > maxPolicy {
			count--
		}
		documents = append(documents, string(document(actions[:count], jsontext.WithIndent("  "))))
		actions = actions[count:]
	}
	return documents
}

// document returns the policy that allows some actions on every resource.
func document(actions []string, options ...json.Options) []byte {
	text, err := json.Marshal(policy{Version: "2012-10-17", Statement: []statement{{Effect: "Allow", Action: actions, Resource: "*"}}}, options...)
	if err != nil {
		panic("write a policy of the generated actions: " + err.Error())
	}
	return text
}
