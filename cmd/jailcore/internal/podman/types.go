package podman

import (
	"encoding/json"
	"time"
)

// Field distinguishes omission from a field set to zero or null. Podman
// represents some valid empty collections as null, without omitting the key.
type Field[T any] struct {
	Value T
	Set   bool
}

func (f *Field[T]) UnmarshalJSON(data []byte) error {
	f.Set = true
	return json.Unmarshal(data, &f.Value)
}

type Container struct {
	Name            string
	ID              string
	Created         time.Time
	Pod             *string
	State           *ContainerState
	EffectiveCaps   Field[[]string]
	BoundingCaps    Field[[]string]
	Mounts          []Mount
	NetworkSettings *NetworkSettings
	Config          *Config
	HostConfig      *HostConfig
}

type ContainerState struct {
	Status  string
	Running *bool
}

type Mount struct {
	Type        string
	Name        string
	Source      *string
	Destination string
	RW          *bool
	Propagation *string
}

type NetworkSettings struct {
	Networks map[string]*Endpoint
}

type Endpoint struct {
	NetworkID string // Empty or omitted on stopped endpoints.
	Gateway   string
	IPAddress string
}

type Config struct {
	User   string
	Env    []string
	Labels Field[map[string]string]
}

type HostConfig struct {
	Memory, MemorySwap  int64
	CPUPeriod, CPUQuota int64
	PidsLimit           int64
	ReadonlyRootfs      *bool
	Privileged          *bool
	CapAdd              Field[[]string]
	Devices             Field[[]json.RawMessage]
	SecurityOpt         []string
	PidMode             *string
	IpcMode             *string
	UTSMode             *string
	NetworkMode         *string
	Tmpfs               map[string]string
	UsernsMode          string
	IDMappings          *IDMappings
	PortBindings        Field[map[string][]PortBinding]
}

type IDMappings struct {
	UIDMap []string
	GIDMap []string
}

type PortBinding struct {
	HostIP   string
	HostPort string
}

type Network struct {
	Name        string
	ID          string
	Driver      string
	Created     time.Time
	Internal    *bool
	DNS         *bool `json:"dns_enabled"`
	IPv6        *bool `json:"ipv6_enabled"`
	DNSEnabled  *bool
	IPv6Enabled *bool
	Subnets     []Subnet
	Labels      map[string]string
}

type Subnet struct {
	Subnet string
}

type Volume struct {
	Labels     Field[map[string]string]
	Mountpoint string
}

// Retention defaults unlabelled homes to persistent. A malformed label
// requires explicit recovery and never authorizes automatic deletion.
func Retention(labels map[string]string) string {
	v, ok := labels["jailbox.ephemeral-home"]
	if !ok {
		return "false"
	}
	if v == "true" || v == "false" {
		return v
	}
	return "corrupt"
}
