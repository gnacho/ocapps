package auth

import (
	"context"
	"encoding/json"
	"net/http"
)

// adminRoleID is the fixed id of the built-in administrator role of OpenCloud.
const adminRoleID = "71881883-1768-46bd-a24d-a356a2afdf7f"

// IsAdmin asks Graph whether the credentials of the request belong to an
// OpenCloud administrator. Any failure means no. It is not cached: a role can
// change, and it is only asked when there is something for administrators.
func (v *GraphValidator) IsAdmin(ctx context.Context, r *http.Request) bool {
	c, ok := credentials(r)
	if !ok {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.meURL+"?$expand=appRoleAssignments", nil)
	if err != nil {
		return false
	}
	if c.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.Bearer)
	} else {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := v.st.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	var me struct {
		AppRoleAssignments []struct {
			AppRoleID string `json:"appRoleId"`
		} `json:"appRoleAssignments"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&me) != nil {
		return false
	}
	for _, a := range me.AppRoleAssignments {
		if a.AppRoleID == adminRoleID {
			return true
		}
	}
	return false
}
