package appadmin

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// serviceIDPattern is the device's own rule for a service identifier.
//
// The device rejects anything else with an opaque 422, so the rule is
// mirrored here and a bad identifier is refused before it is sent. The rule
// is lower case letters, digits, underscore and dash, up to 64 characters.
var serviceIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// MaxServiceIDLength is the longest service identifier the device accepts.
const MaxServiceIDLength = 64

// ValidateServiceID checks a service identifier against the device's rule.
//
// The check is strict: the identifier is not trimmed, lower cased or
// otherwise repaired. An identifier with a space in it, an uppercase letter
// or a slash is refused rather than quietly changed, because a name the
// device does not recognise is worse than a name that was rejected here.
//
// The returned error is an *Error with KindInvalid, so a caller can tell a
// locally refused request apart from one the device refused.
func ValidateServiceID(id string) error {
	if id == "" {
		return invalidError("ValidateServiceID", "the service id is empty")
	}
	if len(id) > MaxServiceIDLength {
		return invalidError("ValidateServiceID", fmt.Sprintf(
			"the service id is %d characters long, the device accepts at most %d",
			len(id), MaxServiceIDLength))
	}
	if !serviceIDPattern.MatchString(id) {
		return invalidError("ValidateServiceID",
			"the service id must use lower case letters, digits, underscore and dash only")
	}
	return nil
}

// ReservedService describes a core service that the console must not destroy.
type ReservedService struct {
	// ID is the service identifier that is reserved.
	ID string
	// Reason says why the service is protected, in a sentence a person can
	// read in an interface.
	Reason string
}

// The core services of a device.
//
// These are the services that hold the device together: the app manager this
// package talks to, the device's own native model application, the owner's
// dashboards and uploaders, and this console. Stopping or removing any of
// them takes out part of the device, and the app manager in particular is
// the service that would carry out the removal.
//
// The identifiers come from the reference deployment scripts and the
// reference local-model tooling, which are the only places the device's own
// service names have been recorded.
var reservedServices = []ReservedService{
	{ID: "pocket-comfyui", Reason: "Manage this private image workspace through the ComfyUI card."},
	{
		ID:     "compose-manager",
		Reason: "This is the device's own app manager. It carries out every install, start, stop and removal, so damaging it takes out app management itself.",
	},
	{
		ID:     "tiiny_model",
		Reason: "This is the device's native model application. It serves the models that are already installed on the device.",
	},
	{
		ID:     "tiiny-model",
		Reason: "This is the device's native model application under its dashed spelling. It serves the models that are already installed on the device.",
	},
	{
		ID:     "ainode-local-models",
		Reason: "This is the owner's local model uploader. It carries USB model imports and the conversion jobs that depend on them.",
	},
	{
		ID:     "ainode-pocket",
		Reason: "This is the owner's dashboard and inference gateway. It is the service the console was built to replace, and it may still be running.",
	},
	{
		ID:     "pocket-console",
		Reason: "This is the Pocket Console itself. Removing it would remove the interface that asked for the removal.",
	},
}

// reservedServicePrefixes protects whole families of services.
//
// The owner's services all share the "ainode-" prefix, which covers the
// dashboard, the local model uploader and the transient conversion jobs
// ("ainode-job-<id>"). A conversion job is worth protecting as much as the
// dashboard is: removing one half way through a model import leaves a
// half-imported model behind.
var reservedServicePrefixes = []struct {
	Prefix string
	Reason string
}{
	{
		Prefix: "ainode-",
		Reason: "Services with this prefix belong to the owner's own tooling: the dashboard, the local model uploader and the running conversion jobs.",
	},
}

// IsReservedServiceID reports whether a service identifier names a protected
// core service.
func IsReservedServiceID(id string) bool {
	_, ok := ReservedReason(id)
	return ok
}

// ReservedReason returns why a service identifier is protected.
//
// The second return value is false when the identifier is not reserved, so a
// caller can use one call for both questions.
func ReservedReason(id string) (string, bool) {
	for _, service := range reservedServices {
		if service.ID == id {
			return service.Reason, true
		}
	}
	for _, family := range reservedServicePrefixes {
		if strings.HasPrefix(id, family.Prefix) {
			return family.Reason, true
		}
	}
	return "", false
}

// ReservedServices returns the protected core services, sorted by identifier.
//
// The list is the single service identifiers that are reserved by name. The
// "ainode-" family is not in it, because it covers an open ended set of
// identifiers; IsReservedServiceID is the way to ask about one.
func ReservedServices() []ReservedService {
	out := make([]ReservedService, len(reservedServices))
	copy(out, reservedServices)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// reservedOverride is the permission to act on a protected core service.
//
// It is deliberately not constructible from outside this package. The
// privileged path needs an authenticated console role, an audit trail and a
// deliberate act by an operator, and none of those exist yet. Until they do,
// the protection cannot be lifted by accident: allowReservedOverride always
// refuses, and the zero value of this type grants nothing.
//
// The type exists so that the protection is a decision in one place rather
// than a scattering of checks, and so that a future lane can add the real
// permission without touching the rest of this package.
type reservedOverride struct {
	granted bool
}

// allowReservedOverride returns the privileged permission to act on a
// protected core service.
//
// It always refuses today. It exists as the documented seam for the future
// privileged override, and it fails loudly rather than returning a permission
// that nothing checks.
func allowReservedOverride() (reservedOverride, error) {
	return reservedOverride{}, invalidError("allowReservedOverride",
		"the privileged reserved-service override is not available in this build")
}

// hasReservedOverride reports whether the privileged permission is in place.
func (c *Client) hasReservedOverride() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reservedOverride.granted
}

// setReservedOverride records the privileged permission.
//
// It is internal on purpose: nothing outside this package can hold the
// permission, so the protection cannot be lifted by a caller. A future lane
// that implements the privileged path calls this once, with a permission it
// obtained from an authenticated console role.
func (c *Client) setReservedOverride(override reservedOverride) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reservedOverride = override
}

// checkDestructive refuses a destructive call on a protected core service.
//
// The call is refused before anything is sent to the device, so a refused
// request leaves no trace on the device at all.
//
// op names the call for the error, and action is what the call would have
// done to the service, in a phrase that reads in a sentence.
func (c *Client) checkDestructive(op, action, id string) error {
	if c.hasReservedOverride() {
		return nil
	}
	if reason, ok := ReservedReason(id); ok {
		return protectedError(op, fmt.Sprintf(
			"%q is a protected core service and cannot be %s: %s", id, action, reason))
	}
	return nil
}
