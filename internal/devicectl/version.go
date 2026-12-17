package devicectl

import (
	"fmt"
	"regexp"
)

// versionPattern is the shape of a firmware version the device's update routes
// accept.
//
// The reference client holds the device to the same rule, and it is the rule
// that keeps a version safe to put into a query string: the pattern admits
// nothing but digits and dots, so a version cannot carry a path separator, a
// second query or a fragment into the request.
var versionPattern = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+){1,3}$`)

// ValidateVersion checks a firmware version against that shape.
//
// The check is made here, before the version reaches the device, so that a
// version like "latest" or "../reset" is refused with a clear message rather
// than sent to the device as a request for something else.
func ValidateVersion(version string) error {
	if version == "" {
		return fmt.Errorf("devicectl: the firmware version is empty")
	}
	if !versionPattern.MatchString(version) {
		return fmt.Errorf("devicectl: %q is not a firmware version the device accepts", version)
	}
	return nil
}
