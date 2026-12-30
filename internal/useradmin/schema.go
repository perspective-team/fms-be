// Package useradmin manages the control room accounts and their access per site (old modules/users). Global routes: an
// account can belong to many sites, so they are not under a site address.
package useradmin

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// UserGrantDTO is the access of an account to one site (old UserGrant).
type UserGrantDTO struct {
	SiteID   string `json:"siteId"`
	RoleID   string `json:"roleId"`
	IsActive bool   `json:"isActive"`
}

// UserDeniedDTO says per action why the caller may not do it; a missing key means it is allowed.
type UserDeniedDTO struct {
	Grant      *string `json:"grant,omitempty" enum:"demo_actor,not_admin,not_visible,self,target_global,target_demo,other_site,developer_only,password_pending"`
	Status     *string `json:"status,omitempty" enum:"demo_actor,not_admin,not_visible,self,target_global,target_demo,other_site,developer_only,password_pending"`
	Reset      *string `json:"reset,omitempty" enum:"demo_actor,not_admin,not_visible,self,target_global,target_demo,other_site,developer_only,password_pending"`
	GlobalRole *string `json:"global_role,omitempty" enum:"demo_actor,not_admin,not_visible,self,target_global,target_demo,other_site,developer_only,password_pending"`
}

// UserAdminRowDTO is one account as the caller may see it (old UserAdminRow).
type UserAdminRowDTO struct {
	ID                 string         `json:"id" doc:"Username."`
	FullName           string         `json:"fullName"`
	Title              *string        `json:"title"`
	IsActive           bool           `json:"isActive"`
	GlobalRole         *string        `json:"globalRole" enum:"developer,central_admin"`
	IsDemo             bool           `json:"isDemo"`
	MustChangePassword bool           `json:"mustChangePassword"`
	Grants             []UserGrantDTO `json:"grants" doc:"Only the sites the caller manages."`
	OtherSites         bool           `json:"otherSites" doc:"The account also has access rows on sites the caller does not manage."`
	Denied             UserDeniedDTO  `json:"denied"`
}

// UserMeDTO is the caller of the users page.
type UserMeDTO struct {
	ID         string  `json:"id"`
	GlobalRole *string `json:"globalRole" enum:"developer,central_admin"`
	CanEdit    bool    `json:"canEdit" doc:"False for a demo account: it may look only."`
}

// UserSiteDTO is a site the caller manages.
type UserSiteDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UserRoleDTO is a role that can be given per site.
type UserRoleDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UsersDTO is the old UsersData.
type UsersDTO struct {
	Me    UserMeDTO         `json:"me"`
	Sites []UserSiteDTO     `json:"sites"`
	Roles []UserRoleDTO     `json:"roles"`
	Users []UserAdminRowDTO `json:"users"`
}

// UsersOutput is GET /api/users.
type UsersOutput struct {
	Body struct {
		Data UsersDTO `json:"data"`
	}
}

// UserChangedDTO is the answer of a change: the row after it.
type UserChangedDTO struct {
	User UserAdminRowDTO `json:"user"`
}

// UserChangedOutput is `ok({ user })`.
type UserChangedOutput struct {
	Body struct {
		Data UserChangedDTO `json:"data"`
	}
}

// UserPasswordDTO is the row with its temporary password.
type UserPasswordDTO struct {
	User              UserAdminRowDTO `json:"user"`
	TemporaryPassword string          `json:"temporaryPassword" doc:"Shown once, never stored in clear."`
}

// UserPasswordOutput is the answer with a temporary password; it must not be cached.
type UserPasswordOutput struct {
	CacheControl string `header:"Cache-Control" doc:"no-store"`
	Body         struct {
		Data UserPasswordDTO `json:"data"`
	}
}

// UserNewGrantBody is one entry of `grants` of a new account.
type UserNewGrantBody struct {
	SiteID *string `json:"siteId,omitempty" doc:"Required. 1 to 64 characters."`
	RoleID *string `json:"roleId,omitempty" doc:"Required. 1 to 64 characters."`
}

// UserCreateBody is createUserSchema.
type UserCreateBody struct {
	Username   *string            `json:"username,omitempty" doc:"Required. Trimmed and lower-cased; 3 to 32 of a-z, 0-9, dot, underscore, dash."`
	FullName   *string            `json:"fullName,omitempty" doc:"Required. Trimmed, 1 to 80 characters."`
	Title      *string            `json:"title,omitempty" doc:"Optional, trimmed, at most 80 characters."`
	GlobalRole *string            `json:"globalRole,omitempty" doc:"Optional: developer or central_admin (opens every site, then grants must be empty)."`
	Grants     []UserNewGrantBody `json:"grants,omitempty" doc:"Required, may be empty only with a globalRole. At most 100, each site once."`
}

// UserCreateInput is POST /api/users.
type UserCreateInput struct {
	RawBody []byte
	Body    UserCreateBody

	user NewUser
}

// UserGrantBody is grantSchema: a key that is not sent keeps its value.
type UserGrantBody struct {
	RoleID   *string `json:"roleId,omitempty" doc:"Role for the site; required when the account has no row there yet."`
	IsActive *bool   `json:"isActive,omitempty" doc:"At least one of roleId and isActive must be sent."`
}

// UserGrantInput is PUT /api/users/{id}/sites/{siteId}.
type UserGrantInput struct {
	ID      string `path:"id"`
	SiteID  string `path:"siteId"`
	RawBody []byte
	Body    UserGrantBody
}

// UserStatusBody is statusSchema.
type UserStatusBody struct {
	IsActive *bool `json:"isActive,omitempty" doc:"Required."`
}

// UserStatusInput is PUT /api/users/{id}/status.
type UserStatusInput struct {
	ID      string `path:"id"`
	RawBody []byte
	Body    UserStatusBody
}

// UserGlobalRoleBody is globalRoleSchema.
type UserGlobalRoleBody struct {
	GlobalRole *string `json:"globalRole,omitempty" nullable:"true" doc:"Required: developer, central_admin, or null to take the role away."`
}

// UserGlobalRoleInput is PUT /api/users/{id}/global-role.
type UserGlobalRoleInput struct {
	ID      string `path:"id"`
	RawBody []byte
	Body    UserGlobalRoleBody
}

// UserIDInput is POST /api/users/{id}/password.
type UserIDInput struct {
	ID string `path:"id"`
}
