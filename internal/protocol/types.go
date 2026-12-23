package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

const (
	JoinPath                    = "/api/worker/join"
	RejoinPath                  = "/api/worker/rejoin"
	SyncPath                    = "/api/worker/sync"
	HeartbeatPath               = "/api/worker/heartbeat"
	DetachPath                  = "/api/worker/detach"
	ReleasePath                 = "/api/worker/releases/"
	CertificatePath             = "/api/worker/certificates/"
	HTTP01Capability            = "acme-http01"
	IPCertificateCapability     = "acme-http01-ip"
	IPv6Capability              = "ipv6"
	HTTPIPv6Capability          = "http-listener-ipv6"
	BodySizeCapability          = "site-body-size"
	RuntimeLimitsCapability     = "runtime-limits"
	RouteTuningCapability       = "route-tuning"
	UpstreamKeepaliveCapability = "upstream-keepalive"
	HTTPPolicyCapability        = "site-http-policy"
	LogFollowCapability         = "log-follow"
	LogPageCapability           = "log-page"
	LogSeekCapability           = "log-seek"
	LogStructuredCapability     = "log-structured"
	IPAccessCapability          = "site-ip-access"
	IPRealCapability            = "site-ip-realip"
	AccessControlCapability     = "access-control"
	IPBlacklistCapability       = "ip-blacklist"
	HostMetricsCapability       = "host-metrics"
	LocalIngressCapability      = "local-ingress-profile"
	ManagedIngressCapability    = "managed-ingress"
	ServerNameRoutingCapability = "server-name-routing"
	DomainStateCapability       = "domain-state"
	CompactHeartbeatCapability  = "compact-heartbeat"
	DockerCapability            = "docker"
	DetachCapability            = "detach"
)

type JoinRequest struct {
	ExpectedNodeID           string `json:"expectedNodeId,omitempty"`
	ExpectedReleasePublicKey string `json:"expectedReleasePublicKey,omitempty"`
	Token                    string `json:"token"`
	Hostname                 string `json:"hostname"`
	OS                       string `json:"os"`
	Arch                     string `json:"arch"`
	Version                  string `json:"version"`
}

type JoinResponse struct {
	NodeID           string `json:"nodeId"`
	Token            string `json:"token"`
	ReleasePublicKey string `json:"releasePublicKey"`
}

type Route struct {
	OriginTLS      *OriginTLS        `json:"originTls,omitempty"`
	CacheStatic    bool              `json:"cacheStatic,omitempty"`
	Path           string            `json:"path"`
	Match          string            `json:"match,omitempty"` // prefix (default) or exact
	Type           string            `json:"type,omitempty"`  // proxy (default) or static
	Target         string            `json:"target,omitempty"`
	ProxyHost      string            `json:"proxyHost,omitempty"`
	UpstreamID     string            `json:"upstreamId,omitempty"`
	AccessPolicyID string            `json:"accessPolicyId,omitempty"`
	WebSocket      bool              `json:"webSocket"`
	SSE            bool              `json:"sse,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	StripPrefix    bool              `json:"stripPrefix,omitempty"`
	StaticPaths    map[string]string `json:"staticPaths,omitempty"` // Master, keyed by Worker ID
	StaticPath     string            `json:"staticPath,omitempty"`  // resolved in a Worker snapshot
	Index          string            `json:"index,omitempty"`
	SPAFallback    bool              `json:"spaFallback,omitempty"`
}

type UpstreamServer struct {
	Address string `json:"address"`
	Weight  int    `json:"weight,omitempty"`
	Backup  bool   `json:"backup,omitempty"`
}

type Upstream struct {
	OriginTLS   *OriginTLS                  `json:"originTls,omitempty"`
	ID          string                      `json:"id"`
	Name        string                      `json:"name"`
	Algorithm   string                      `json:"algorithm"`        // round_robin, least_conn, ip_hash
	Scheme      string                      `json:"scheme,omitempty"` // http or https
	Servers     []UpstreamServer            `json:"servers"`
	Scope       string                      `json:"scope,omitempty"` // shared (legacy default) or workers
	NodeIDs     []string                    `json:"nodeIds,omitempty"`
	NodeServers map[string][]UpstreamServer `json:"nodeServers,omitempty"`

	Keepalive               int `json:"keepalive,omitempty"`
	KeepaliveRequests       int `json:"keepaliveRequests,omitempty"`
	KeepaliveTimeoutSeconds int `json:"keepaliveTimeoutSeconds,omitempty"`
}

type Site struct {
	Protection          *Protection     `json:"protection,omitempty"`
	LocalIngress        string          `json:"localIngress,omitempty"`
	ManagedIngress      *ManagedIngress `json:"managedIngress,omitempty"`
	DefaultHTTP         bool            `json:"defaultHttp,omitempty"`
	DefaultHTTPS        bool            `json:"defaultHttps,omitempty"`
	HSTS                bool            `json:"hsts,omitempty"`
	RedirectHTTPSStatus int             `json:"redirectHttpsStatus,omitempty"`
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Domains             []string        `json:"domains"`
	ServerNamePatterns  []string        `json:"serverNamePatterns,omitempty"`
	DisabledDomains     []string        `json:"disabledDomains,omitempty"`
	HTTPPort            int             `json:"httpPort"`
	HTTPSPort           int             `json:"httpsPort"`
	HTTP2               bool            `json:"http2,omitempty"`
	IPv6                bool            `json:"ipv6,omitempty"`
	HTTPIPv6            *bool           `json:"httpIpv6,omitempty"`
	MaxBodyMiB          int             `json:"maxBodyMiB,omitempty"`
	CertificateID       string          `json:"certificateId,omitempty"`
	RedirectHTTPS       bool            `json:"redirectHttps"`
	Enabled             bool            `json:"enabled"`
	Routes              []Route         `json:"routes"`
	NodeIDs             []string        `json:"nodeIds,omitempty"`
	IPAccess            *IPAccess       `json:"ipAccess,omitempty"`
	AccessPolicyID      string          `json:"accessPolicyId,omitempty"`
}

func (s Site) HTTPListenIPv6() bool {
	if s.HTTPIPv6 != nil {
		return *s.HTTPIPv6
	}
	return s.IPv6
}

func (s Site) ListensIPv6() bool {
	return s.HTTPPort > 0 && s.HTTPListenIPv6() || s.HTTPSPort > 0 && s.IPv6
}

// ManagedIngress contains server bodies. Listener, names, certificates and
// active HTTP-01 tokens are rendered separately from the Site and Snapshot.
type ManagedIngress struct {
	HTTP   string `json:"http,omitempty"`
	HTTPS  string `json:"https,omitempty"`
	Shared string `json:"shared,omitempty"`
}

type AccessEntry struct {
	CIDR string `json:"cidr"`
	Note string `json:"note,omitempty"`
}

// BlockedSource applies on the containing Worker. A blank SiteID and Domain
// apply the network to every HTTP service on that Worker.
type BlockedSource struct {
	ID     string `json:"id"`
	CIDR   string `json:"cidr"`
	SiteID string `json:"siteId,omitempty"`
	Domain string `json:"domain,omitempty"`
}

type AccessPolicy struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Mode      string        `json:"mode"`
	Entries   []AccessEntry `json:"entries"`
	UpdatedAt string        `json:"updatedAt,omitempty"`
}

func (s Site) AccessPolicyIDs() []string {
	var ids []string
	if s.AccessPolicyID != "" {
		ids = append(ids, s.AccessPolicyID)
	}
	for _, route := range s.Routes {
		if route.AccessPolicyID != "" {
			ids = append(ids, route.AccessPolicyID)
		}
	}
	return ids
}

type IPAccess struct {
	Mode           string   `json:"mode"`
	Addresses      []string `json:"addresses"`
	SourceHeader   string   `json:"sourceHeader,omitempty"`
	TrustedProxies []string `json:"trustedProxies,omitempty"`
}

type Certificate struct {
	ID       string `json:"id"`
	ChainPEM string `json:"chainPem"`
	KeyPEM   string `json:"keyPem"`
}

type Challenge struct {
	IPv6             bool   `json:"ipv6,omitempty"`
	Domain           string `json:"domain"`
	Token            string `json:"token"`
	KeyAuthorization string `json:"keyAuthorization"`
}

type LogPolicy struct {
	HTTPExtra         string `json:"httpExtra,omitempty"`
	WorkerProcesses   string `json:"workerProcesses,omitempty"`
	WorkerConnections int    `json:"workerConnections,omitempty"`
	Enabled           bool   `json:"enabled"`
	MaxMegabytes      int    `json:"maxMegabytes"`
	KeepFiles         int    `json:"keepFiles"`
	ErrorLevel        string `json:"errorLevel,omitempty"`
}

const HTTPExtraCapability = "http-extra"

type Snapshot struct {
	Streams              []Stream        `json:"streams,omitempty"`
	Revision             int64           `json:"revision"`
	Sites                []Site          `json:"sites"`
	Upstreams            []Upstream      `json:"upstreams"`
	Certificates         []Certificate   `json:"certificates"`
	AccessPolicies       []AccessPolicy  `json:"accessPolicies,omitempty"`
	BlockedSources       []BlockedSource `json:"blockedSources,omitempty"`
	BlacklistExemptHosts []string        `json:"blacklistExemptHosts,omitempty"`
	Challenges           []Challenge     `json:"challenges,omitempty"`
	LogPolicy            LogPolicy       `json:"logPolicy"`
}

type Metrics struct {
	AutoBanHits     []AutoBanHit     `json:"autoBanHits,omitempty"`
	LogPendingBytes int64            `json:"logPendingBytes,omitempty"`
	LogSkippedBytes int64            `json:"logSkippedBytes,omitempty"`
	LogLagSeconds   int64            `json:"logLagSeconds,omitempty"`
	Time            time.Time        `json:"time"`
	CPUPercent      float64          `json:"cpuPercent"`
	MemoryPercent   float64          `json:"memoryPercent"`
	Connections     int64            `json:"connections"`
	Requests        int64            `json:"requests"`
	Sites           []SiteMetrics    `json:"sites,omitempty"`
	Hosts           []HostMetrics    `json:"hosts,omitempty"`
	BlocklistHits   map[string]int64 `json:"blocklistHits,omitempty"`
}

// Counts describe the time window ending at Metrics.Time, rather than process lifetime totals.
type SiteMetrics struct {
	SiteID       string  `json:"siteId"`
	Requests     int64   `json:"requests"`
	Errors4xx    int64   `json:"errors4xx"`
	Errors5xx    int64   `json:"errors5xx"`
	Bytes        int64   `json:"bytes"`
	SumLatencyMS float64 `json:"sumLatencyMs"`
}

type LogQuery struct {
	ID            string    `json:"id"`
	SiteID        string    `json:"siteId,omitempty"`
	Kind          string    `json:"kind,omitempty"` // access, error, or worker
	Search        string    `json:"search,omitempty"`
	Status        int       `json:"status,omitempty"`
	Limit         int       `json:"limit"`
	Since         time.Time `json:"since,omitempty"`
	Until         time.Time `json:"until,omitempty"`
	Traffic       bool      `json:"traffic,omitempty"`
	Follow        bool      `json:"follow,omitempty"`
	Page          bool      `json:"page,omitempty"`
	CurrentFile   bool      `json:"currentFile,omitempty"`
	Preset        string    `json:"preset,omitempty"`
	Cursor        string    `json:"cursor,omitempty"`
	Hosts         []string  `json:"hosts,omitempty"`
	Methods       []string  `json:"methods,omitempty"`
	StatusClasses []int     `json:"statusClasses,omitempty"`
	Client        string    `json:"client,omitempty"`
	PathPrefix    string    `json:"pathPrefix,omitempty"`
	RequestID     string    `json:"requestId,omitempty"`
	Upstream      string    `json:"upstream,omitempty"`
	UpstreamID    string    `json:"upstreamId,omitempty"`
	MinDurationMS float64   `json:"minDurationMs,omitempty"`
	Blocked       bool      `json:"blocked,omitempty"`
	ScanStats     bool      `json:"scanStats,omitempty"`
}

const MaxLogCursor = 32 << 10
const MaxLogPageEntries = 100

const TrafficDetailCapability = "traffic-detail"

type TrafficPath struct {
	Host     string `json:"host"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	Requests int64  `json:"requests"`
	Bytes    int64  `json:"bytes"`
}

type TrafficDetail struct {
	Requests int64         `json:"requests"`
	Bytes    int64         `json:"bytes"`
	Paths    []TrafficPath `json:"paths"`
	First    *time.Time    `json:"first,omitempty"`
	Limited  bool          `json:"limited,omitempty"`
}

type LogEntry struct {
	RateStatus     string            `json:"rateStatus,omitempty"`
	Protection     string            `json:"protection,omitempty"`
	Time           time.Time         `json:"time"`
	Kind           string            `json:"kind"`
	SiteID         string            `json:"siteId,omitempty"`
	NodeID         string            `json:"nodeId,omitempty"`
	Level          string            `json:"level,omitempty"`
	Host           string            `json:"host,omitempty"`
	Method         string            `json:"method,omitempty"`
	Path           string            `json:"path,omitempty"`
	Scheme         string            `json:"scheme,omitempty"`
	Authority      string            `json:"authority,omitempty"`
	Client         string            `json:"client,omitempty"`
	Location       string            `json:"location,omitempty"`
	LocationSource string            `json:"locationSource,omitempty"`
	Peer           string            `json:"peer,omitempty"`
	HTTPProtocol   string            `json:"httpProtocol,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	RequestID      string            `json:"requestId,omitempty"`
	Status         int               `json:"status,omitempty"`
	BlockedBy      string            `json:"blockedBy,omitempty"`
	Upstream       string            `json:"upstream,omitempty"`
	UpstreamID     string            `json:"upstreamId,omitempty"`
	DurationMS     float64           `json:"durationMs,omitempty"`
	Bytes          int64             `json:"bytes,omitempty"`
	Revision       int64             `json:"revision,omitempty"`
	Message        string            `json:"message,omitempty"`
}

type LogResult struct {
	ID           string         `json:"id"`
	Entries      []LogEntry     `json:"entries"`
	Error        string         `json:"error,omitempty"`
	Cursor       string         `json:"cursor,omitempty"`
	PageStart    string         `json:"pageStart,omitempty"`
	ScanLimited  bool           `json:"scanLimited,omitempty"`
	ScannedBytes int64          `json:"scannedBytes,omitempty"`
	ScannedUntil *time.Time     `json:"scannedUntil,omitempty"`
	Earliest     *time.Time     `json:"earliest,omitempty"`
	Stats        *LogStats      `json:"stats,omitempty"`
	More         bool           `json:"more,omitempty"`
	Gap          bool           `json:"gap,omitempty"`
	Traffic      *TrafficDetail `json:"traffic,omitempty"`
}

type Release struct {
	ID        string `json:"id"`
	Version   string `json:"version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"`
}

type UpgradeResult struct {
	Attempt   string           `json:"attempt,omitempty"`
	ReleaseID string           `json:"releaseId"`
	Status    string           `json:"status"`
	Error     string           `json:"error,omitempty"`
	Transfer  *ReleaseTransfer `json:"transfer,omitempty"`
}

const UpgradeDownloading = "downloading"

func (r *UpgradeResult) Matches(releaseID, attempt string) bool {
	return r != nil && r.ReleaseID == releaseID && r.Attempt == attempt
}

type SyncRequest struct {
	DynamicBanTag        string          `json:"dynamicBanTag,omitempty"`
	NginxReleaseID       string          `json:"nginxReleaseId,omitempty"`
	NginxPreviousVersion string          `json:"nginxPreviousVersion,omitempty"`
	NginxResult          *UpgradeResult  `json:"nginxResult,omitempty"`
	AutoBanTag           string          `json:"autoBanTag,omitempty"`
	UpstreamResult       *UpstreamResult `json:"upstreamResult,omitempty"`
	ConfirmOnline        bool            `json:"confirmOnline,omitempty"`
	RevisionHighWater    int64           `json:"revisionHighWater,omitempty"`
	NodeID               string          `json:"nodeId"`
	NodeInfoTag          string          `json:"nodeInfoTag,omitempty"`
	Version              string          `json:"version,omitempty"`
	NginxVersion         string          `json:"nginxVersion,omitempty"`
	Capabilities         []string        `json:"capabilities,omitempty"`
	AppliedRevision      int64           `json:"appliedRevision"`
	AttemptedRevision    int64           `json:"attemptedRevision"`
	ApplyError           string          `json:"applyError,omitempty"`
	Metrics              *Metrics        `json:"metrics,omitempty"`
	Logs                 *LogResult      `json:"logs,omitempty"`
	ReadingLogPage       bool            `json:"readingLogPage,omitempty"`
	Upgrade              *UpgradeResult  `json:"upgrade,omitempty"`
	ActiveCertificateJob string          `json:"activeCertificateJob,omitempty"`
}

type SyncResponse struct {
	NginxSnapshot    *Snapshot       `json:"nginxSnapshot,omitempty"`
	DynamicBans      *DynamicBans    `json:"dynamicBans,omitempty"`
	NginxUpgrade     *NginxUpgrade   `json:"nginxUpgrade,omitempty"`
	AutoBanTag       string          `json:"autoBanTag,omitempty"`
	AutoBan          *AutoBanPolicy  `json:"autoBan,omitempty"`
	UpstreamProbe    *UpstreamProbe  `json:"upstreamProbe,omitempty"`
	Detach           bool            `json:"detach,omitempty"`
	CompactHeartbeat bool            `json:"compactHeartbeat,omitempty"`
	NeedNodeInfo     bool            `json:"needNodeInfo,omitempty"`
	UpgradeAttempt   string          `json:"upgradeAttempt,omitempty"`
	Snapshot         *Snapshot       `json:"snapshot,omitempty"`
	LogQuery         *LogQuery       `json:"logQuery,omitempty"`
	Release          *Release        `json:"release,omitempty"`
	CertificateJob   *CertificateJob `json:"certificateJob,omitempty"`
}

type CertificateJob struct {
	ID               string    `json:"id"`
	CertificateID    string    `json:"certificateId"`
	Email            string    `json:"email"`
	Domains          []string  `json:"domains"`
	Staging          bool      `json:"staging"`
	PreviousChainPEM string    `json:"previousChainPem,omitempty"`
	Deadline         time.Time `json:"deadline"`
}

type CertificateChallenge struct {
	NodeID           string `json:"nodeId"`
	Action           string `json:"action"`
	Domain           string `json:"domain"`
	Token            string `json:"token"`
	KeyAuthorization string `json:"keyAuthorization"`
}

type CertificateResult struct {
	NodeID   string `json:"nodeId"`
	ChainPEM string `json:"chainPem,omitempty"`
	KeyPEM   string `json:"keyPem,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (release Release) signatureMessage() []byte {
	// All six fields, including size and target, are authenticated by the signature.
	release.Signature = ""
	message, _ := json.Marshal(release)
	return message
}

func (release *Release) Sign(key ed25519.PrivateKey) {
	release.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, release.signatureMessage()))
}

func (release Release) Verify(publicKey string) error {
	return verifyReleaseSignature(publicKey, release.Signature, release.signatureMessage())
}

func verifyReleaseSignature(publicKey, encodedSignature string, message []byte) error {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("invalid release public key")
	}
	signature, err := base64.StdEncoding.DecodeString(encodedSignature)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(key), message, signature) {
		return errors.New("invalid release signature")
	}
	return nil
}
