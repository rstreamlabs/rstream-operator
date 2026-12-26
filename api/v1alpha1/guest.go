// See LICENSE file in the project root for license information.

package v1alpha1

// GuestRequiredAnnotation survives field pruning by an older CRD.
const GuestRequiredAnnotation = "tunnels.rstream.io/require-guest"

func (s *RstreamTunnelSpec) GuestAccess() *HTTPGuestSpec {
	if s.HTTP == nil || s.HTTP.Auth == nil {
		return nil
	}
	return s.HTTP.Auth.Guest
}
