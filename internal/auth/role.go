package auth

type Role string

const (
	RoleAdmin    Role = "admin"
	RoleApprover Role = "approver"
	RoleViewer   Role = "viewer"
)

func (r Role) Valid() bool {
	switch r {
	case RoleAdmin, RoleApprover, RoleViewer:
		return true
	default:
		return false
	}
}

func (r Role) CanApprove() bool {
	return r == RoleAdmin || r == RoleApprover
}

func (r Role) CanAdminister() bool {
	return r == RoleAdmin
}
