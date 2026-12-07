package groups

type Group struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
	Priority    string `json:"priority"`

	GroupType string  `json:"group_type"`
	RoleID    *string `json:"role_id,omitempty"`
	PolicyID  *string `json:"policy_id,omitempty"`
}
