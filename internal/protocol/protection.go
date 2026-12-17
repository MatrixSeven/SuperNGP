package protocol

const GeoDropCapability = "geo-drop"
const ProtectionCapability = "http-protection"
const RateLimitCapability = "limit-req"
const NetworkFilePath = "/api/worker/networks/"

type Protection struct {
	Rate        *RateLimit   `json:"rate,omitempty"`
	Blocks      []MatchRule  `json:"blocks,omitempty"`
	Lists       []NetworkRef `json:"lists,omitempty"`
	Maintenance *Maintenance `json:"maintenance,omitempty"`
}
type RateLimit struct {
	Prefix  string `json:"prefix,omitempty"`
	RPS     int    `json:"rps"`
	Burst   int    `json:"burst,omitempty"`
	Observe bool   `json:"observe,omitempty"`
}
type MatchRule struct {
	Field  string `json:"field"`
	Header string `json:"header,omitempty"`
	Match  string `json:"match"`
	Value  string `json:"value"`
}
type NetworkRef struct {
	Drop   bool   `json:"drop,omitempty"`
	ID     string `json:"id"`
	Digest string `json:"digest,omitempty"` // resolved in the snapshot
}
type Maintenance struct {
	Message string   `json:"message,omitempty"`
	Except  []string `json:"except,omitempty"`
}
