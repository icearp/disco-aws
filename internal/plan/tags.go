package plan

import "strings"

// IsTagKey reports whether a member of a structure holds the key of a tag, by its name. Most
// services call it Key, and KMS TagKey. The generator finds tags with it, and the engine reads
// them with it.
func IsTagKey(name string) bool { return strings.HasSuffix(strings.ToLower(name), "key") }

// IsTagValue reports the same of the value of a tag.
func IsTagValue(name string) bool { return strings.HasSuffix(strings.ToLower(name), "value") }
