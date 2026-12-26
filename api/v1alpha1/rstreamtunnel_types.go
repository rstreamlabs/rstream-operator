// See LICENSE file in the project root for license information.

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// RstreamTunnelSpec defines the desired state of a rstream tunnel.
// +kubebuilder:validation:XValidation:rule="!has(self.tcpPort) || self.protocol == 'tcp'",message="tcpPort requires protocol tcp"
// +kubebuilder:validation:XValidation:rule="self.protocol != 'tcp' || !has(self.publish) || self.publish",message="protocol tcp requires a published tunnel"
// +kubebuilder:validation:XValidation:rule="self.protocol != 'tcp' || !has(self.type) || self.type == 'bytestream'",message="protocol tcp requires tunnel type bytestream"
// +kubebuilder:validation:XValidation:rule="self.protocol != 'tcp' || !has(self.hostname)",message="protocol tcp does not support hostname"
// +kubebuilder:validation:XValidation:rule="self.protocol != 'tcp' || (!has(self.http) && !has(self.tls))",message="protocol tcp does not support HTTP or TLS settings"
// +kubebuilder:validation:XValidation:rule="!has(self.http) || !has(self.http.cors) || (self.protocol == 'http' && (!has(self.publish) || self.publish))",message="CORS requires a published HTTP tunnel"
// +kubebuilder:validation:XValidation:rule="!has(self.http) || !has(self.http.auth) || !has(self.http.auth.guest) || (self.protocol == 'http' && (!has(self.publish) || self.publish) && (!has(self.http.auth.rstream) || !self.http.auth.rstream) && (!has(self.tls) || ((!has(self.tls.mtls) || !self.tls.mtls) && (!has(self.tls.mode) || self.tls.mode != 'passthrough'))))",message="guests require published HTTP without rstream auth, mTLS or passthrough"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.http) || !has(oldSelf.http.auth) || !has(oldSelf.http.auth.guest) || (has(self.http) && has(self.http.auth) && has(self.http.auth.guest))",message="delete the guest tunnel before removing protection"
type RstreamTunnelSpec struct {
	// ConnectionRef references the rstream connection settings in this namespace.
	// Defaults to a RstreamConnection named default.
	// +optional
	ConnectionRef *corev1.LocalObjectReference `json:"connectionRef,omitempty"`
	// Target is the Kubernetes backend reached by the tunnel agent.
	Target RstreamTunnelTarget `json:"target"`
	// TunnelName overrides the name registered in rstream. By default the operator uses namespace-name.
	// +optional
	TunnelName string `json:"tunnelName,omitempty"`
	// Publish exposes the tunnel through the rstream edge.
	// +kubebuilder:default:=true
	// +optional
	Publish *bool `json:"publish,omitempty"`
	// Protocol is the public protocol exposed by the rstream edge.
	// +kubebuilder:default:=http
	// +optional
	Protocol Protocol `json:"protocol,omitempty"`
	// Type controls bytestream or datagram forwarding. When omitted the operator infers it from protocol/http.version.
	// +optional
	Type TunnelType `json:"type,omitempty"`
	// DatagramGuaranteedDelivery requires reliable delivery for datagram tunnels. When omitted or false, datagram tunnels may use an unreliable fast path.
	// +optional
	DatagramGuaranteedDelivery *bool `json:"datagramGuaranteedDelivery,omitempty"`
	// AllowCrossRegionRouting permits the engine to route payloads across regions when ingress and tunnel owner differ. Same-region traffic remains direct.
	// +optional
	AllowCrossRegionRouting *bool `json:"allowCrossRegionRouting,omitempty"`
	// Hostname sets a stable public hostname. When omitted, the agent obtains a public hostname and reuses it on reconnect.
	// +optional
	Hostname string `json:"hostname,omitempty"`
	// TCPPort requests a previously reserved public port for a published TCP tunnel. When omitted, the engine allocates an ephemeral port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	TCPPort *int32 `json:"tcpPort,omitempty"`
	// Labels are attached to the rstream tunnel inventory object.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// UpstreamTLS tells the edge that the Kubernetes upstream service expects TLS.
	// +optional
	UpstreamTLS *bool `json:"upstreamTLS,omitempty"`
	// TrustedIPs restricts access to the published tunnel by source CIDR.
	// +optional
	TrustedIPs []string `json:"trustedIPs,omitempty"`
	// GeoIP restricts access to the published tunnel by country code.
	// +optional
	GeoIP []string `json:"geoip,omitempty"`
	// HTTP configures HTTP-specific edge behavior.
	// +optional
	HTTP *HTTPSpec `json:"http,omitempty"`
	// TLS configures TLS-specific edge behavior.
	// +optional
	TLS *TLSSpec `json:"tls,omitempty"`
	// Agent customizes the managed data-plane Deployment.
	// +optional
	Agent *AgentSpec `json:"agent,omitempty"`
}

// RstreamTunnelTarget identifies the Kubernetes backend reached by the tunnel agent.
type RstreamTunnelTarget struct {
	// Service targets a Kubernetes Service.
	Service ServiceTarget `json:"service"`
}

// ServiceTarget identifies a Kubernetes Service port.
type ServiceTarget struct {
	// Namespace is the Service namespace. Defaults to the RstreamTunnel namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// Name is the Service name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Port is the Service port name or number.
	Port intstr.IntOrString `json:"port"`
}

// HTTPSpec configures HTTP tunnel behavior.
type HTTPSpec struct {
	// CORS enables browser access from explicit HTTP(S) origins.
	// +optional
	CORS *HTTPCORSSpec `json:"cors,omitempty"`
	// Version selects the HTTP version exposed by the rstream edge.
	// +kubebuilder:default:=http/1.1
	// +optional
	Version HTTPVersion `json:"version,omitempty"`
	// Auth configures edge authentication.
	// +optional
	Auth *HTTPAuthSpec `json:"auth,omitempty"`
	// Gate configures browser challenge behavior.
	// +optional
	Gate *HTTPGateSpec `json:"gate,omitempty"`
}

// HTTPCORSSpec configures browser access without changing edge authentication.
type HTTPCORSSpec struct {
	// AllowedOrigins lists explicit HTTP(S) origins, without paths or wildcards.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=128
	AllowedOrigins []string `json:"allowedOrigins"`
	// AllowedMethods defaults to GET, HEAD and POST.
	// +kubebuilder:validation:MaxItems=128
	// +optional
	AllowedMethods []string `json:"allowedMethods,omitempty"`
	// AllowedHeaders defaults to Authorization and Content-Type.
	// +kubebuilder:validation:MaxItems=128
	// +optional
	AllowedHeaders []string `json:"allowedHeaders,omitempty"`
	// ExposedHeaders lists response headers made available to browser scripts.
	// +kubebuilder:validation:MaxItems=128
	// +optional
	ExposedHeaders []string `json:"exposedHeaders,omitempty"`
	// AllowCredentials permits browser-managed credentials for the listed origins.
	// +optional
	AllowCredentials bool `json:"allowCredentials,omitempty"`
	// MaxAge is the preflight cache lifetime in seconds; zero disables caching.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	// +optional
	MaxAge int64 `json:"maxAge,omitempty"`
}

// HTTPAuthSpec configures HTTP edge authentication.
type HTTPAuthSpec struct {
	// Guest restricts visitors without an rstream account.
	// +optional
	Guest *HTTPGuestSpec `json:"guest,omitempty"`
	// Token enables token authentication at the edge.
	// +optional
	Token *bool `json:"token,omitempty"`
	// Rstream enables rstream account authentication at the edge.
	// +optional
	Rstream *bool `json:"rstream,omitempty"`
}

// HTTPGuestSpec selects one audience or a complete private policy.
// +kubebuilder:validation:XValidation:rule="[has(self.emailDomains),has(self.googleWorkspace),has(self.githubOrg),has(self.microsoftTenant),has(self.policySecretRef)].filter(v,v).size() == 1",message="choose one guest audience"
// +kubebuilder:validation:XValidation:rule="!has(self.policySecretRef) || !has(self.until)",message="put until inside the referenced policy"
type HTTPGuestSpec struct {
	// EmailDomains accepts codes for mailboxes at these exact domains.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=128
	EmailDomains []string `json:"emailDomains,omitempty"`
	// GoogleWorkspace requires this managed domain.
	// +kubebuilder:validation:MinLength=1
	GoogleWorkspace string `json:"googleWorkspace,omitempty"`
	// GitHubOrg requires active membership in this organization.
	// +kubebuilder:validation:MinLength=1
	GitHubOrg string `json:"githubOrg,omitempty"`
	// MicrosoftTenant requires membership in this Entra directory.
	// +kubebuilder:validation:MinLength=1
	MicrosoftTenant string `json:"microsoftTenant,omitempty"`
	// Until is the optional RFC 3339 guest deadline.
	// +kubebuilder:validation:Format=date-time
	Until string `json:"until,omitempty"`
	// PolicySecretRef projects a private YAML policy from the same namespace.
	PolicySecretRef *SecretKeyRef `json:"policySecretRef,omitempty"`
}

// HTTPGateSpec configures HTTP browser challenge behavior.
type HTTPGateSpec struct {
	// Challenge enables edge challenge mode.
	// +optional
	Challenge *bool `json:"challenge,omitempty"`
}

// TLSSpec configures TLS tunnel behavior.
type TLSSpec struct {
	// Mode selects TLS termination behavior at the edge.
	// +optional
	Mode TLSMode `json:"mode,omitempty"`
	// MinVersion is the minimum TLS version accepted by the edge.
	// +kubebuilder:validation:Enum=tls1.2;tls1.3
	// +optional
	MinVersion string `json:"minVersion,omitempty"`
	// ALPNs configures allowed application protocols.
	// +optional
	ALPNs []string `json:"alpns,omitempty"`
	// MTLS enables client mTLS authentication at the edge.
	// +optional
	MTLS *bool `json:"mtls,omitempty"`
}

// AgentSpec customizes the managed data-plane Deployment.
type AgentSpec struct {
	// Image overrides the tunnel agent image. Defaults to the controller --agent-image flag.
	// +optional
	Image string `json:"image,omitempty"`
	// Replicas is intentionally limited to 1 until multi-agent tunnel ownership is explicitly supported.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1
	// +kubebuilder:default:=1
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`
	// Resources configures CPU and memory requests/limits for the agent container.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// PodLabels are merged into the managed Pod template labels.
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
	// PodAnnotations are merged into the managed Pod template annotations.
	// +optional
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// NodeSelector constrains where the agent Pod can run.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Tolerations configures Pod tolerations.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// Affinity configures Pod affinity.
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// PriorityClassName sets the Pod priority class.
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`
}

// RstreamTunnelStatus defines the observed state of RstreamTunnel.
type RstreamTunnelStatus struct {
	// ObservedGeneration is the latest metadata.generation reconciled by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Conditions describe reconciliation, agent readiness, and tunnel connectivity.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// TunnelID is the rstream tunnel identifier reported by the agent.
	// +optional
	TunnelID string `json:"tunnelID,omitempty"`
	// RstreamName is the name registered in rstream.
	// +optional
	RstreamName string `json:"rstreamName,omitempty"`
	// Hostname is the hostname confirmed by the Engine for the published tunnel.
	// +optional
	Hostname string `json:"hostname,omitempty"`
	// ForwardingAddress is the public address for published tunnels or the
	// rstrm:// display address for private tunnels.
	// +optional
	ForwardingAddress string `json:"forwardingAddress,omitempty"`
	// Target is the resolved upstream host:port dialed by the agent.
	// +optional
	Target string `json:"target,omitempty"`
	// AgentDeployment is the managed Deployment name.
	// +optional
	AgentDeployment string `json:"agentDeployment,omitempty"`
	// LastError contains the latest human-readable error reported by the controller or agent.
	// +optional
	LastError string `json:"lastError,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=rstreamtunnels,singular=rstreamtunnel,scope=Namespaced,categories=rstream,shortName=tunnel;rtun;rtunnel
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Protocol",type=string,JSONPath=`.spec.protocol`
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.status.target`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.forwardingAddress`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// RstreamTunnel declares a managed rstream tunnel to a Kubernetes Service.
type RstreamTunnel struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RstreamTunnelSpec   `json:"spec,omitempty"`
	Status RstreamTunnelStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// RstreamTunnelList contains a list of RstreamTunnel.
type RstreamTunnelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RstreamTunnel `json:"items"`
}

func addRstreamTunnelTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion, &RstreamTunnel{}, &RstreamTunnelList{})
	return nil
}
