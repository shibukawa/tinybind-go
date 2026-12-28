package bindcore

import "github.com/shibukawa/tinybind-go/internal/bindcore/bindlite"

// CheckEmail reports whether s is a pragmatic (non-RFC5322) email.
func CheckEmail(s string) bool { return bindlite.CheckEmail(s) }

// CheckUUID reports whether s is a UUID.
func CheckUUID(s string) bool { return bindlite.CheckUUID(s) }

// CheckDate reports whether s is an ISO date (YYYY-MM-DD).
func CheckDate(s string) bool { return bindlite.CheckDate(s) }

// CheckTime reports whether s is an ISO time (HH:MM:SS).
func CheckTime(s string) bool { return bindlite.CheckTime(s) }

// CheckDateTime reports whether s is an RFC 3339 datetime.
func CheckDateTime(s string) bool { return bindlite.CheckDateTime(s) }
