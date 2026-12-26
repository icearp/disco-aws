package plan

// Account is an AWS account whose owner is publicly known.
type Account struct {
	// Name is the name of the owner.
	Name string `json:"Name"`

	// IsProvider says that the account is one of AWS's own.
	IsProvider bool `json:"IsProvider,omitzero"`
}
