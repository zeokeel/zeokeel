package sessionpersistencesqlite

// containsString is shared by the platform-neutral specs; it lives here so the
// unix-only durability spec can be excluded from Windows builds without taking
// the helper with it.
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
