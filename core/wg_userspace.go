package core

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

type UserspaceTunnel struct {
	dev  *device.Device
	tnet *netstack.Net
}

// UserspaceConnect sets up a userspace WireGuard tunnel and returns a handle for protocol probes.
func UserspaceConnect(localPrivKey string, localIP string, remotePubKey string, endpointHost string, endpointPort uint16, allowedIP string) (*UserspaceTunnel, error) {
	localPrivHex, err := normalizeWGKeyForIPC(localPrivKey)
	if err != nil {
		return nil, fmt.Errorf("normalizing local private key: %w", err)
	}
	remotePubHex, err := normalizeWGKeyForIPC(remotePubKey)
	if err != nil {
		return nil, fmt.Errorf("normalizing remote public key: %w", err)
	}

	// 1. Setup Netstack TUN device
	localAddr, err := netip.ParseAddr(localIP)
	if err != nil {
		return nil, fmt.Errorf("parsing local IP %q: %w", localIP, err)
	}

	tun, tnet, err := netstack.CreateNetTUN(
		[]netip.Addr{localAddr},
		[]netip.Addr{netip.MustParseAddr("1.1.1.1")}, // Dummy DNS
		1420, // MTU
	)
	if err != nil {
		return nil, fmt.Errorf("creating netstack tun: %w", err)
	}

	dev := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))

	// 2. Configure Device
	ipc := fmt.Sprintf(`private_key=%s
public_key=%s
endpoint=%s:%d
allowed_ip=%s
persistent_keepalive_interval=25
`, localPrivHex, remotePubHex, endpointHost, endpointPort, allowedIP)

	if err := dev.IpcSet(ipc); err != nil {
		dev.Close()
		return nil, fmt.Errorf("configuring wireguard device: %w", err)
	}

	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, fmt.Errorf("bringing up wireguard device: %w", err)
	}

	// Wait briefly for handshake and routes
	time.Sleep(1 * time.Second)

	return &UserspaceTunnel{
		dev:  dev,
		tnet: tnet,
	}, nil
}

func normalizeWGKeyForIPC(v string) (string, error) {
	k := strings.TrimSpace(v)
	if k == "" {
		return "", fmt.Errorf("empty key")
	}

	if len(k) == 64 {
		if _, err := hex.DecodeString(k); err == nil {
			return strings.ToLower(k), nil
		}
	}

	raw, err := base64.StdEncoding.DecodeString(k)
	if err != nil {
		return "", fmt.Errorf("decoding base64 key: %w", err)
	}
	if len(raw) != 32 {
		return "", fmt.Errorf("invalid key length %d, expected 32", len(raw))
	}

	return hex.EncodeToString(raw), nil
}

// DialTCP dials a TCP target through the virtual WireGuard interface.
func (t *UserspaceTunnel) DialTCP(targetDial string, timeout time.Duration) (net.Conn, error) {
	done := make(chan struct{})
	var dialErr error
	var connection net.Conn

	go func() {
		defer close(done)
		connection, dialErr = t.tnet.Dial("tcp", targetDial)
	}()

	select {
	case <-time.After(timeout):
		t.dev.Close()
		return nil, fmt.Errorf("dial timeout: failed to connect through wireguard tunnel")
	case <-done:
	}

	if dialErr != nil {
		t.dev.Close()
		return nil, fmt.Errorf("dialing %s through wireguard: %w", targetDial, dialErr)
	}

	return connection, nil
}

// ProbeUDPDNS sends a DNS A-record query over UDP and validates a response.
func (t *UserspaceTunnel) ProbeUDPDNS(target string, timeout time.Duration) error {
	done := make(chan struct{})
	var dialErr error
	var connection net.Conn

	go func() {
		defer close(done)
		connection, dialErr = t.tnet.Dial("udp", target)
	}()

	select {
	case <-time.After(timeout):
		return fmt.Errorf("udp dial timeout through wireguard tunnel")
	case <-done:
	}

	if dialErr != nil {
		return fmt.Errorf("udp dial through wireguard tunnel: %w", dialErr)
	}

	defer func() {
		_ = connection.Close()
	}()

	query := buildDNSQuery("example.com")
	if err := connection.SetDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("setting udp deadline: %w", err)
	}

	if _, err := connection.Write(query); err != nil {
		return fmt.Errorf("writing udp probe payload: %w", err)
	}

	buf := make([]byte, 1500)
	n, err := connection.Read(buf)
	if err != nil {
		return fmt.Errorf("reading udp probe payload: %w", err)
	}
	if n < 12 {
		return fmt.Errorf("udp probe response too short: %d bytes", n)
	}

	if buf[0] != query[0] || buf[1] != query[1] {
		return fmt.Errorf("udp probe response id mismatch")
	}
	if (buf[2] & 0x80) == 0 {
		return fmt.Errorf("udp probe response missing DNS response flag")
	}

	return nil
}

func (t *UserspaceTunnel) Close() {
	if t == nil || t.dev == nil {
		return
	}

	t.dev.Close()
}

func buildDNSQuery(domain string) []byte {
	query := make([]byte, 0, 64)
	id := uint16(time.Now().UnixNano() & 0xFFFF)

	header := make([]byte, 12)
	binary.BigEndian.PutUint16(header[0:2], id)
	binary.BigEndian.PutUint16(header[2:4], 0x0100) // recursion desired
	binary.BigEndian.PutUint16(header[4:6], 1)      // one question

	query = append(query, header...)

	labels := splitDomain(domain)
	for _, label := range labels {
		query = append(query, byte(len(label)))
		query = append(query, label...)
	}
	query = append(query, 0x00)       // end of qname
	query = append(query, 0x00, 0x01) // type A
	query = append(query, 0x00, 0x01) // class IN

	return query
}

func splitDomain(domain string) []string {
	if domain == "" {
		return nil
	}

	parts := make([]string, 0, 4)
	start := 0
	for i := 0; i < len(domain); i++ {
		if domain[i] != '.' {
			continue
		}
		if i > start {
			parts = append(parts, domain[start:i])
		}
		start = i + 1
	}

	if start < len(domain) {
		parts = append(parts, domain[start:])
	}

	return parts
}
