package auth

type Role string

const (
	RoleAdmin    Role = "admin"
	RoleApprover Role = "approver"
	RoleViewer   Role = "viewer"
	RoleSystem   Role = "system"
)

func (r Role) Valid() bool {
	switch r {
	case RoleAdmin, RoleApprover, RoleViewer:
		return true
	default:
		return false
	}
}

func (r Role) CanViewDrafts() bool {
	return r == RoleAdmin || r == RoleApprover || r == RoleSystem
}
