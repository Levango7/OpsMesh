package http

import "strings"

// Permission claims are authenticated by the local JWT verifier in extractAuth.
// Roles are not trusted as a substitute for explicit action permissions.
func hasTaskPermission(ctx authContext, permission string) bool {
	for _, granted := range ctx.Roles {
		granted = strings.TrimSpace(granted)
		if granted == permission {
			return true
		}
		if granted == "*" || granted == "admin" {
			return true
		}
		if prefix, ok := strings.CutSuffix(granted, ":*"); ok &&
			strings.HasPrefix(permission, prefix+":") {
			return true
		}
	}
	return false
}
