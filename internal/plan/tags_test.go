package plan_test

import (
	"testing"

	"github.com/icearp/disco-aws/internal/plan"
)

// TestTagMembers covers "a member with the shape of tags" in the generation table of the design.
func TestTagMembers(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		name       string
		key, value bool
	}{
		{name: "Key", key: true},
		{name: "TagKey", key: true},
		{name: "key", key: true},
		{name: "Value", value: true},
		{name: "TagValue", value: true},
		{name: "value", value: true},
		{name: "KeyId"},
		{name: "Values"},
	} {
		if key, value := plan.IsTagKey(one.name), plan.IsTagValue(one.name); key != one.key || value != one.value {
			t.Errorf("%s is a key: %t, a value: %t, want %t and %t", one.name, key, value, one.key, one.value)
		}
	}
}
