package kube

// Just enough of the Kubernetes object model for the manifests apothecary
// writes — plain JSON-tagged structs, no apimachinery. Fields are added as a
// manifest needs them; everything is omitempty so an unset field means "the
// server's default".

type TypeMeta struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
}

type ObjectMeta struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	// UID is the API server's, set on what it answers (never on a manifest).
	UID         string            `json:"uid,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type LabelSelector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
}

// --- core/v1 -----------------------------------------------------------------

type Pod struct {
	TypeMeta `json:",inline"`
	Metadata ObjectMeta `json:"metadata"`
	Spec     PodSpec    `json:"spec"`
	Status   PodStatus  `json:"status,omitempty"`
}

type PodSpec struct {
	RestartPolicy                 string `json:"restartPolicy,omitempty"`
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`
	RuntimeClassName              string `json:"runtimeClassName,omitempty"`
	// HostUsers false gives the pod a user namespace of its own, the kubelet
	// choosing the mapping; nil (the default) keeps it in the host's.
	HostUsers                    *bool               `json:"hostUsers,omitempty"`
	ServiceAccountName           string              `json:"serviceAccountName,omitempty"`
	AutomountServiceAccountToken *bool               `json:"automountServiceAccountToken,omitempty"`
	EnableServiceLinks           *bool               `json:"enableServiceLinks,omitempty"`
	DNSPolicy                    string              `json:"dnsPolicy,omitempty"`
	DNSConfig                    *PodDNSConfig       `json:"dnsConfig,omitempty"`
	Hostname                     string              `json:"hostname,omitempty"`
	InitContainers               []Container         `json:"initContainers,omitempty"`
	Containers                   []Container         `json:"containers"`
	Volumes                      []Volume            `json:"volumes,omitempty"`
	NodeSelector                 map[string]string   `json:"nodeSelector,omitempty"`
	SecurityContext              *PodSecurityContext `json:"securityContext,omitempty"`
}

type PodSecurityContext struct {
	FSGroup        *int64          `json:"fsGroup,omitempty"`
	RunAsNonRoot   *bool           `json:"runAsNonRoot,omitempty"`
	RunAsUser      *int64          `json:"runAsUser,omitempty"`
	RunAsGroup     *int64          `json:"runAsGroup,omitempty"`
	SeccompProfile *SeccompProfile `json:"seccompProfile,omitempty"`
}

// SeccompProfile names a pod's or a container's seccomp profile:
// RuntimeDefault is the container runtime's own.
type SeccompProfile struct {
	Type string `json:"type"`
}

type PodDNSConfig struct {
	Nameservers []string          `json:"nameservers,omitempty"`
	Searches    []string          `json:"searches,omitempty"`
	Options     []PodDNSConfigOpt `json:"options,omitempty"`
}

type PodDNSConfigOpt struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

type Container struct {
	Name            string                `json:"name"`
	Image           string                `json:"image"`
	ImagePullPolicy string                `json:"imagePullPolicy,omitempty"`
	Command         []string              `json:"command,omitempty"`
	Args            []string              `json:"args,omitempty"`
	Env             []EnvVar              `json:"env,omitempty"`
	Ports           []ContainerPort       `json:"ports,omitempty"`
	VolumeMounts    []VolumeMount         `json:"volumeMounts,omitempty"`
	VolumeDevices   []VolumeDevice        `json:"volumeDevices,omitempty"` // a raw-block claim, as a device node
	SecurityContext *SecurityContext      `json:"securityContext,omitempty"`
	ReadinessProbe  *Probe                `json:"readinessProbe,omitempty"`
	StartupProbe    *Probe                `json:"startupProbe,omitempty"`
	LivenessProbe   *Probe                `json:"livenessProbe,omitempty"`
	RestartPolicy   string                `json:"restartPolicy,omitempty"` // "Always" on an init container = native sidecar
	Resources       *ResourceRequirements `json:"resources,omitempty"`
	// TerminationMessagePolicy FallbackToLogsOnError puts the tail of a
	// failed container's log in its status, where Stuck reads it.
	TerminationMessagePolicy string `json:"terminationMessagePolicy,omitempty"`
}

type ResourceRequirements struct {
	Requests map[string]string `json:"requests,omitempty"`
	Limits   map[string]string `json:"limits,omitempty"`
}

type EnvVar struct {
	Name      string        `json:"name"`
	Value     string        `json:"value,omitempty"`
	ValueFrom *EnvVarSource `json:"valueFrom,omitempty"`
}

type EnvVarSource struct {
	SecretKeyRef *SecretKeySelector `json:"secretKeyRef,omitempty"`
}

type SecretKeySelector struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

type ContainerPort struct {
	Name          string `json:"name,omitempty"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol,omitempty"`
}

type VolumeMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
}

// VolumeDevice is a raw-block claim (volumeMode: Block) in a container, as
// the device node at DevicePath.
type VolumeDevice struct {
	Name       string `json:"name"`
	DevicePath string `json:"devicePath"`
}

type SecurityContext struct {
	Privileged               *bool           `json:"privileged,omitempty"`
	AllowPrivilegeEscalation *bool           `json:"allowPrivilegeEscalation,omitempty"`
	Capabilities             *Capabilities   `json:"capabilities,omitempty"`
	RunAsUser                *int64          `json:"runAsUser,omitempty"`
	RunAsGroup               *int64          `json:"runAsGroup,omitempty"`
	RunAsNonRoot             *bool           `json:"runAsNonRoot,omitempty"`
	ReadOnlyRootFilesystem   *bool           `json:"readOnlyRootFilesystem,omitempty"`
	SeccompProfile           *SeccompProfile `json:"seccompProfile,omitempty"`
	// ProcMount "Unmasked" gives the container a /proc without the
	// runtime's masked and read-only paths (only with hostUsers: false).
	ProcMount       string           `json:"procMount,omitempty"`
	AppArmorProfile *AppArmorProfile `json:"appArmorProfile,omitempty"`
}

type AppArmorProfile struct {
	Type string `json:"type"`
}

type Capabilities struct {
	Add  []string `json:"add,omitempty"`
	Drop []string `json:"drop,omitempty"`
}

type Probe struct {
	Exec                *ExecAction    `json:"exec,omitempty"`
	HTTPGet             *HTTPGetAction `json:"httpGet,omitempty"`
	TCPSocket           *TCPSocket     `json:"tcpSocket,omitempty"`
	InitialDelaySeconds int            `json:"initialDelaySeconds,omitempty"`
	PeriodSeconds       int            `json:"periodSeconds,omitempty"`
	TimeoutSeconds      int            `json:"timeoutSeconds,omitempty"`
	FailureThreshold    int            `json:"failureThreshold,omitempty"`
}

type ExecAction struct {
	Command []string `json:"command"`
}

type HTTPGetAction struct {
	Path string `json:"path"`
	Port int    `json:"port"`
}

type TCPSocket struct {
	Port int `json:"port"`
}

type Volume struct {
	Name                  string                             `json:"name"`
	EmptyDir              *EmptyDirVolumeSource              `json:"emptyDir,omitempty"`
	PersistentVolumeClaim *PersistentVolumeClaimVolumeSource `json:"persistentVolumeClaim,omitempty"`
	Secret                *SecretVolumeSource                `json:"secret,omitempty"`
	HostPath              *HostPathVolumeSource              `json:"hostPath,omitempty"`
}

// HostPathVolumeSource is a path of the node's; Type is the kubelet's check
// of what is there (CharDevice: a character device, else the pod fails).
type HostPathVolumeSource struct {
	Path string `json:"path"`
	Type string `json:"type,omitempty"`
}

type EmptyDirVolumeSource struct {
	Medium    string `json:"medium,omitempty"`
	SizeLimit string `json:"sizeLimit,omitempty"`
}

type PersistentVolumeClaimVolumeSource struct {
	ClaimName string `json:"claimName"`
}

type SecretVolumeSource struct {
	SecretName  string `json:"secretName"`
	DefaultMode *int32 `json:"defaultMode,omitempty"`
}

type PodStatus struct {
	Phase                 string            `json:"phase,omitempty"`
	PodIP                 string            `json:"podIP,omitempty"`
	Conditions            []PodCondition    `json:"conditions,omitempty"`
	InitContainerStatuses []ContainerStatus `json:"initContainerStatuses,omitempty"`
	ContainerStatuses     []ContainerStatus `json:"containerStatuses,omitempty"`
}

type PodCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type ContainerStatus struct {
	Name         string         `json:"name"`
	Ready        bool           `json:"ready"`
	RestartCount int            `json:"restartCount"`
	State        ContainerState `json:"state,omitempty"`
	// LastState is how the previous run of a restarted container ended.
	LastState ContainerState `json:"lastState,omitempty"`
}

// ContainerState is which of its states a container is in (one is set).
type ContainerState struct {
	Waiting    *ContainerStateWaiting    `json:"waiting,omitempty"`
	Running    *ContainerStateRunning    `json:"running,omitempty"`
	Terminated *ContainerStateTerminated `json:"terminated,omitempty"`
}

type ContainerStateWaiting struct {
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type ContainerStateRunning struct {
	StartedAt string `json:"startedAt,omitempty"`
}

type ContainerStateTerminated struct {
	ExitCode int    `json:"exitCode"`
	Reason   string `json:"reason,omitempty"`
	// Message is the runtime's (a StartError's), or the log's tail under
	// FallbackToLogsOnError.
	Message string `json:"message,omitempty"`
}

// Ready reports the pod's Ready condition.
func (s PodStatus) Ready() bool {
	for _, c := range s.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// Unschedulable is the scheduler's message when it found no node for the
// pod (PodScheduled False, reason Unschedulable: "0/3 nodes are available:
// 3 Insufficient cpu"); "" while the pod is scheduled or not yet tried.
// ok tells an Unschedulable pod with no message from a schedulable one.
func (s PodStatus) Unschedulable() (msg string, ok bool) {
	for _, c := range s.Conditions {
		if c.Type == "PodScheduled" && c.Status == "False" && c.Reason == "Unschedulable" {
			return c.Message, true
		}
	}
	return "", false
}

type PersistentVolumeClaim struct {
	TypeMeta `json:",inline"`
	Metadata ObjectMeta `json:"metadata"`
	Spec     PVCSpec    `json:"spec"`
}

type PVCSpec struct {
	AccessModes      []string             `json:"accessModes"`
	StorageClassName *string              `json:"storageClassName,omitempty"`
	Resources        ResourceRequirements `json:"resources"`
	// VolumeMode: "Block" is a raw device; "" is the default, Filesystem.
	VolumeMode string `json:"volumeMode,omitempty"`
}

type Secret struct {
	TypeMeta   `json:",inline"`
	Metadata   ObjectMeta        `json:"metadata"`
	Type       string            `json:"type,omitempty"`
	StringData map[string]string `json:"stringData,omitempty"`
	Data       map[string][]byte `json:"data,omitempty"` // base64 on the wire
}

type Service struct {
	TypeMeta `json:",inline"`
	Metadata ObjectMeta  `json:"metadata"`
	Spec     ServiceSpec `json:"spec"`
}

type ServiceSpec struct {
	Selector  map[string]string `json:"selector,omitempty"`
	Ports     []ServicePort     `json:"ports"`
	ClusterIP string            `json:"clusterIP,omitempty"`
	Type      string            `json:"type,omitempty"`
}

type ServicePort struct {
	Name       string `json:"name,omitempty"`
	Port       int    `json:"port"`
	TargetPort int    `json:"targetPort,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
}

// --- apps/v1 -----------------------------------------------------------------

type Deployment struct {
	TypeMeta `json:",inline"`
	Metadata ObjectMeta     `json:"metadata"`
	Spec     DeploymentSpec `json:"spec"`
}

type DeploymentSpec struct {
	Replicas *int32              `json:"replicas,omitempty"`
	Strategy *DeploymentStrategy `json:"strategy,omitempty"`
	Selector LabelSelector       `json:"selector"`
	Template PodTemplateSpec     `json:"template"`
}

type DeploymentStrategy struct {
	Type string `json:"type"`
}

type PodTemplateSpec struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PodSpec    `json:"spec"`
}

// --- networking.k8s.io/v1 ------------------------------------------------------

type NetworkPolicy struct {
	TypeMeta `json:",inline"`
	Metadata ObjectMeta        `json:"metadata"`
	Spec     NetworkPolicySpec `json:"spec"`
}

type NetworkPolicySpec struct {
	PodSelector LabelSelector       `json:"podSelector"`
	PolicyTypes []string            `json:"policyTypes"`
	Ingress     []NetworkPolicyRule `json:"ingress,omitempty"`
	Egress      []NetworkPolicyRule `json:"egress,omitempty"`
}

// NetworkPolicyRule is an ingress (From) or egress (To) rule.
type NetworkPolicyRule struct {
	From  []NetworkPolicyPeer `json:"from,omitempty"`
	To    []NetworkPolicyPeer `json:"to,omitempty"`
	Ports []NetworkPolicyPort `json:"ports,omitempty"`
}

type NetworkPolicyPeer struct {
	PodSelector       *LabelSelector `json:"podSelector,omitempty"`
	NamespaceSelector *LabelSelector `json:"namespaceSelector,omitempty"`
	IPBlock           *IPBlock       `json:"ipBlock,omitempty"`
}

type IPBlock struct {
	CIDR   string   `json:"cidr"`
	Except []string `json:"except,omitempty"`
}

type NetworkPolicyPort struct {
	Protocol string `json:"protocol,omitempty"`
	Port     int    `json:"port,omitempty"`
}

// --- v1 nodes, node.k8s.io/v1 ----------------------------------------------------

// Node is what a fit check reads of a node: its labels, whether it is
// cordoned, and what it can give pods.
type Node struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     NodeSpec   `json:"spec"`
	Status   NodeStatus `json:"status"`
}

type NodeSpec struct {
	Unschedulable bool `json:"unschedulable,omitempty"`
}

type NodeStatus struct {
	// Allocatable is what pods may request in all ("16310588Ki", "8").
	Allocatable map[string]string `json:"allocatable,omitempty"`
}

// NodeList is `get nodes -o json`.
type NodeList struct {
	Items []Node `json:"items"`
}

// RuntimeClass is what a fit check reads of one: the overhead every pod of
// the class is charged on top of its containers, and the nodes it runs on.
type RuntimeClass struct {
	Metadata   ObjectMeta              `json:"metadata"`
	Overhead   *RuntimeClassOverhead   `json:"overhead,omitempty"`
	Scheduling *RuntimeClassScheduling `json:"scheduling,omitempty"`
}

type RuntimeClassOverhead struct {
	PodFixed map[string]string `json:"podFixed,omitempty"`
}

type RuntimeClassScheduling struct {
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
}

// --- helpers -------------------------------------------------------------------

func Ptr[T any](v T) *T { return &v }

func PodType() TypeMeta        { return TypeMeta{APIVersion: "v1", Kind: "Pod"} }
func PVCType() TypeMeta        { return TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"} }
func SecretType() TypeMeta     { return TypeMeta{APIVersion: "v1", Kind: "Secret"} }
func ServiceType() TypeMeta    { return TypeMeta{APIVersion: "v1", Kind: "Service"} }
func DeploymentType() TypeMeta { return TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"} }
func NetworkPolicyType() TypeMeta {
	return TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"}
}

// NamespaceSelector selects one namespace by name (every namespace carries
// the kubernetes.io/metadata.name label).
func NamespaceSelector(ns string) *LabelSelector {
	return &LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns}}
}
