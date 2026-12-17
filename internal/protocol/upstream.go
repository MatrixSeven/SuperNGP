package protocol

const (
	OriginTLSCapability     = "origin-tls"
	UpstreamProbeCapability = "upstream-probe"
)

// A non-nil policy always verifies the origin. Nginx uses the same name for
// certificate verification and, unless explicitly disabled, TLS SNI.
type OriginTLS struct {
	ServerName string `json:"serverName"`
	DisableSNI bool   `json:"disableSni,omitempty"`
	CAPEM      string `json:"caPem,omitempty"`
}

// The Master resolves a single saved backend for the addressed Worker.
type UpstreamProbe struct {
	ID        string     `json:"id"`
	Target    string     `json:"target"`
	Host      string     `json:"host,omitempty"`
	Head      bool       `json:"head,omitempty"`
	OriginTLS *OriginTLS `json:"originTls,omitempty"`
	GroupID   string     `json:"groupId,omitempty"`
}

type UpstreamResult struct {
	ID    string      `json:"id"`
	Steps []ProbeStep `json:"steps"`
}

type ProbeStep struct {
	Stage  string `json:"stage"`
	Millis int64  `json:"millis"`
	Detail string `json:"detail"`
	Failed bool   `json:"failed,omitempty"`
}
