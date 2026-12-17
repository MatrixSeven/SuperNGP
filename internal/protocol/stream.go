package protocol

const (
	StreamTCP = "stream-tcp"
	StreamUDP = "stream-udp"
)

// Stream is an enabled listener with backends already resolved for its Worker.
type Stream struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Protocol  string           `json:"protocol"`
	ListenIP  string           `json:"listenIp"`
	Port      int              `json:"port"`
	Servers   []UpstreamServer `json:"servers,omitempty"`
	Algorithm string           `json:"algorithm,omitempty"`
}
