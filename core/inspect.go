package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"

	base "github.com/InvestNetwork/investnet-blockchain/types"
	v1 "github.com/InvestNetwork/investnet-blockchain/types/v1"
	v3 "github.com/InvestNetwork/investnet-blockchain/x/session/types/v3"
	sdkcore "github.com/InvestNetwork/investnet-go-sdk/core"
	"github.com/InvestNetwork/investnet-go-sdk/libs/log"
	"github.com/InvestNetwork/investnet-go-sdk/node"
	sdktypes "github.com/InvestNetwork/investnet-go-sdk/types"
	"github.com/InvestNetwork/investnet-go-sdk/utils"
	"github.com/InvestNetwork/investnet-go-sdk/wireguard"

	"github.com/InvestNetwork/investnet-dvpnhealthx/database"
)

const (
	sessionPollInterval = 5 * time.Second
	handshakeMaxRetries = 3
	maxDetailLength     = 512
	maxRawResultLength  = 4096
)

var handshakeHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec
		},
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	},
}

type InspectResult struct {
	Status         string `json:"status"`
	FailurePhase   string `json:"failure_phase,omitempty"`
	ChainActive    bool   `json:"chain_active"`
	APIPortOpen    bool   `json:"api_port_open"`
	SessionStarted bool   `json:"session_started"`
	HandshakeOK    bool   `json:"handshake_ok"`
	WGTunnelOK     bool   `json:"wg_tunnel_ok"`
	TCPOK          bool   `json:"tcp_ok"`
	UDPOK          bool   `json:"udp_ok"`
	LatencyMS      int64  `json:"latency_ms"`
	Timestamp      int64  `json:"timestamp"`
	Price          string `json:"price,omitempty"`
	EndpointUsed   string `json:"endpoint_used,omitempty"`
	Wallet         string `json:"wallet,omitempty"`
	Detail         string `json:"detail,omitempty"`
}

func (c *Context) waitForSessionActive(ctx context.Context, client *sdkcore.Client, id uint64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for active session canceled: %w", ctx.Err())
		default:
		}

		session, err := client.Session(ctx, id)
		if err == nil && session != nil && session.GetStatus().Equal(v1.StatusActive) {
			return nil
		}

		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("session %d did not become active in time: %w", id, err)
			}
			return fmt.Errorf("session %d did not become active in time", id)
		}

		time.Sleep(sessionPollInterval)
	}
}

func (c *Context) broadcastTxWithClient(ctx context.Context, client *sdkcore.Client, msgs ...sdk.Msg) error {
	if len(msgs) == 0 {
		return nil
	}

	txResp, txRes, err := client.BroadcastTxCommit(ctx, msgs...)
	if err != nil {
		return fmt.Errorf("broadcasting tx commit: %w", err)
	}

	log.Debug(
		"Transaction broadcasted successfully",
		"code", fmt.Sprintf("%s/%d", txRes.TxResult.Codespace, txRes.TxResult.Code),
		"gas", fmt.Sprintf("%d/%d", txRes.TxResult.GasUsed, txRes.TxResult.GasWanted),
		"hash", txResp.Hash,
		"height", txRes.Height,
		"msgs", len(msgs),
	)

	return nil
}

func probeNodePort(remoteAddr string) error {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.Dial("tcp", remoteAddr)
	if err != nil {
		return fmt.Errorf("tcp dial failed: %w", err)
	}
	_ = conn.Close()

	return nil
}

func doHandshake(ctx context.Context, wallet *SessionWallet, wgPubKey string, remoteAddr string, sessionID uint64) (*node.InitHandshakeResult, error) {
	wgPeerReq := map[string]string{
		"public_key": wgPubKey,
	}

	req := &node.InitHandshakeRequestBody{
		ID: sessionID,
	}
	var err error
	if req.Data, err = json.Marshal(wgPeerReq); err != nil {
		return nil, fmt.Errorf("encoding session %d data: %w", sessionID, err)
	}

	signature, pubKey, err := wallet.Client.Sign(wallet.Name, req.Msg())
	if err != nil {
		return nil, fmt.Errorf("signing session %d data: %w", sessionID, err)
	}

	req.PubKey = normalizeHandshakePubKeyType(utils.EncodePubKey(pubKey))
	req.Signature = base64.StdEncoding.EncodeToString(signature)
	if _, err := req.AccAddr(); err != nil {
		return nil, fmt.Errorf("wallet %q uses unsupported pubkey format for node handshake: %w", wallet.Name, err)
	}

	var body []byte
	if body, err = json.Marshal(req); err != nil {
		return nil, fmt.Errorf("marshaling handshake request: %w", err)
	}

	var lastErr error
	for _, scheme := range []string{"https", "http"} {
		endpoint := scheme + "://" + remoteAddr

		httpReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if reqErr != nil {
			lastErr = fmt.Errorf("creating handshake request for %q: %w", endpoint, reqErr)
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json; charset=utf-8")

		resp, doErr := handshakeHTTPClient.Do(httpReq)
		if doErr != nil {
			lastErr = fmt.Errorf("performing handshake request to %q: %w", endpoint, doErr)
			continue
		}

		if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("handshake request to %q failed with HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
			continue
		}

		var apiResp sdktypes.Response
		decErr := json.NewDecoder(resp.Body).Decode(&apiResp)
		_ = resp.Body.Close()
		if decErr != nil {
			lastErr = fmt.Errorf("decoding handshake response from %q: %w", endpoint, decErr)
			continue
		}
		if err := apiResp.Err(); err != nil {
			lastErr = fmt.Errorf("handshake response error from %q: %w", endpoint, err)
			continue
		}

		buf, mErr := json.Marshal(apiResp.Result)
		if mErr != nil {
			lastErr = fmt.Errorf("marshaling handshake result from %q: %w", endpoint, mErr)
			continue
		}

		var result node.InitHandshakeResult
		if err := json.Unmarshal(buf, &result); err != nil {
			lastErr = fmt.Errorf("unmarshaling handshake result from %q: %w", endpoint, err)
			continue
		}

		return &result, nil
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("handshake failed with unknown transport error")
	}

	return nil, lastErr
}

func normalizeHandshakePubKeyType(v string) string {
	if strings.HasPrefix(v, "eth_secp256k1:") {
		return "ethsecp256k1:" + strings.TrimPrefix(v, "eth_secp256k1:")
	}

	return v
}

func marshalInspectResult(result InspectResult) ([]byte, error) {
	return json.Marshal(result)
}

func decodeInspectResult(payload []byte) (InspectResult, error) {
	result := InspectResult{}
	if err := json.Unmarshal(payload, &result); err != nil {
		return InspectResult{}, fmt.Errorf("decoding inspect result payload: %w", err)
	}

	return result, nil
}

func truncateString(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}

	return s[:max]
}

func truncateBytes(b []byte, max int) []byte {
	if max <= 0 || len(b) <= max {
		return b
	}

	out := make([]byte, max)
	copy(out, b[:max])

	return out
}

func failurePhaseRank(phase string) int {
	switch phase {
	case "chain_active":
		return 1
	case "api_port_open":
		return 2
	case "session_started":
		return 3
	case "handshake_ok":
		return 4
	case "wg_tunnel_ok":
		return 5
	case "tcp_ok":
		return 6
	case "udp_ok":
		return 7
	default:
		return 0
	}
}

func maybeUpdateBestFailure(best *InspectResult, bestRank *int, candidate InspectResult) {
	candidateRank := failurePhaseRank(candidate.FailurePhase)
	if candidateRank > *bestRank {
		*best = candidate
		*bestRank = candidateRank
		return
	}

	if candidateRank == *bestRank && best.Detail == "" && candidate.Detail != "" {
		*best = candidate
	}
}

// NativeInspect performs a native VPN health check using the direct PAYG model.
func (c *Context) NativeInspect(ctx context.Context, addr string) ([]byte, error) {
	wallet, err := c.AcquireWallet(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquiring wallet for inspection: %w", err)
	}
	defer c.ReleaseWallet(wallet)

	result := InspectResult{
		Status:         "failed",
		FailurePhase:   "chain_active",
		Timestamp:      time.Now().Unix(),
		Wallet:         wallet.Name,
		ChainActive:    false,
		APIPortOpen:    false,
		SessionStarted: false,
		HandshakeOK:    false,
		WGTunnelOK:     false,
		TCPOK:          false,
		UDPOK:          false,
	}

	nodeAddr, err := base.NodeAddressFromBech32(addr)
	if err != nil {
		result.Detail = fmt.Sprintf("parsing node address %q: %v", addr, err)
		return marshalInspectResult(result)
	}

	n, err := c.Client().Node(ctx, nodeAddr)
	if err != nil {
		result.Detail = fmt.Sprintf("querying node from blockchain: %v", err)
		return marshalInspectResult(result)
	}
	if n == nil {
		result.Detail = "node not found on blockchain"
		return marshalInspectResult(result)
	}
	if !n.Status.Equal(v1.StatusActive) {
		result.Detail = fmt.Sprintf("node status is %q, expected active", n.Status.String())
		return marshalInspectResult(result)
	}
	result.ChainActive = true

	if len(n.GigabytePrices) == 0 {
		result.FailurePhase = "session_started"
		result.Detail = "node has no gigabyte prices"
		return marshalInspectResult(result)
	}
	result.Price = n.GigabytePrices[0].String()

	if len(n.RemoteAddrs) == 0 {
		result.FailurePhase = "api_port_open"
		result.Detail = "node has no remote addresses"
		return marshalInspectResult(result)
	}

	openEndpoints := make([]string, 0, len(n.RemoteAddrs))
	for _, endpoint := range n.RemoteAddrs {
		if err := probeNodePort(endpoint); err != nil {
			log.Warn("Skipping endpoint with closed API port", "node", addr, "endpoint", endpoint, "cause", err)
			continue
		}
		openEndpoints = append(openEndpoints, endpoint)
	}
	if len(openEndpoints) == 0 {
		result.FailurePhase = "api_port_open"
		result.Detail = "all advertised API endpoints are closed"
		return marshalInspectResult(result)
	}
	result.APIPortOpen = true

	accAddr, err := wallet.Client.MsgFromAddr()
	if err != nil {
		result.FailurePhase = "session_started"
		result.Detail = fmt.Sprintf("resolving sender address: %v", err)
		return marshalInspectResult(result)
	}

	sessions, _, err := wallet.Client.SessionsForAccount(ctx, accAddr, nil)
	if err != nil {
		result.FailurePhase = "session_started"
		result.Detail = fmt.Sprintf("querying existing sessions: %v", err)
		return marshalInspectResult(result)
	}

	var cancelMsgs []sdk.Msg
	for _, s := range sessions {
		switch {
		case s.GetStatus().Equal(v1.StatusActive):
			cancelMsgs = append(cancelMsgs, &v3.MsgCancelSessionRequest{
				From: accAddr.String(),
				ID:   s.GetID(),
			})
		default:
			continue
		}
	}

	if len(cancelMsgs) > 0 {
		if err := c.broadcastTxWithClient(ctx, wallet.Client, cancelMsgs...); err != nil {
			result.FailurePhase = "session_started"
			result.Detail = fmt.Sprintf("canceling orphan sessions: %v", err)
			return marshalInspectResult(result)
		}
	}

	sessionID, err := wallet.Client.NodeStartSession(ctx, nodeAddr, 1, 0, n.GigabytePrices[0])
	if err != nil {
		result.FailurePhase = "session_started"
		result.Detail = fmt.Sprintf("starting PAYG session: %v", err)
		return marshalInspectResult(result)
	}
	result.SessionStarted = true

	if err := c.waitForSessionActive(ctx, wallet.Client, sessionID, 45*time.Second); err != nil {
		result.FailurePhase = "session_started"
		result.Detail = fmt.Sprintf("waiting for session activation: %v", err)
		return marshalInspectResult(result)
	}

	defer func() {
		cancelMsg := &v3.MsgCancelSessionRequest{
			From: accAddr.String(),
			ID:   sessionID,
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		if err := c.broadcastTxWithClient(closeCtx, wallet.Client, cancelMsg); err != nil {
			log.Error("Failed to close test session", "id", sessionID, "wallet", wallet.Name, "error", err)
		}
	}()

	ephemeralWgPrivKey, ephemeralWgPubKey, err := GenerateWireGuardKeyPair()
	if err != nil {
		result.FailurePhase = "handshake_ok"
		result.Detail = fmt.Sprintf("generating ephemeral wireguard keys: %v", err)
		return marshalInspectResult(result)
	}

	var lastErr error
	bestFailure := result
	bestFailureRank := failurePhaseRank(result.FailurePhase)
	for _, endpoint := range openEndpoints {
		endpointResult := result
		endpointResult.EndpointUsed = endpoint
		endpointResult.Detail = ""
		endpointResult.HandshakeOK = false
		endpointResult.WGTunnelOK = false
		endpointResult.TCPOK = false
		endpointResult.UDPOK = false
		endpointResult.LatencyMS = 0

		var handshakeRes *node.InitHandshakeResult
		for attempt := 1; attempt <= handshakeMaxRetries; attempt++ {
			handshakeRes, err = doHandshake(ctx, wallet, ephemeralWgPubKey, endpoint, sessionID)
			if err == nil {
				break
			}
			lastErr = err
			if attempt < handshakeMaxRetries {
				time.Sleep(3 * time.Second)
			}
		}
		if err != nil {
			endpointResult.FailurePhase = "handshake_ok"
			endpointResult.Detail = fmt.Sprintf("handshake failed on endpoint %q: %v", endpoint, lastErr)
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}
		endpointResult.HandshakeOK = true

		var wgPeerRes wireguard.AddPeerResponse
		if err := json.Unmarshal(handshakeRes.Data, &wgPeerRes); err != nil {
			lastErr = fmt.Errorf("unmarshaling wireguard peer response: %w", err)
			endpointResult.FailurePhase = "handshake_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}
		if len(wgPeerRes.Metadata) == 0 || len(wgPeerRes.Addrs) == 0 {
			lastErr = fmt.Errorf("missing wireguard metadata or assigned address")
			endpointResult.FailurePhase = "handshake_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}

		host, _, err := net.SplitHostPort(endpoint)
		if err != nil {
			lastErr = fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
			endpointResult.FailurePhase = "wg_tunnel_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}

		nodeWgPubKey := wgPeerRes.Metadata[0].PublicKey.String()
		nodeWgPort := wgPeerRes.Metadata[0].Port
		assignedIP := strings.Split(wgPeerRes.Addrs[0].String(), "/")[0]

		tunnelStart := time.Now()
		tunnel, err := UserspaceConnect(
			ephemeralWgPrivKey,
			assignedIP,
			nodeWgPubKey,
			host,
			nodeWgPort,
			"0.0.0.0/0",
		)
		if err != nil {
			lastErr = fmt.Errorf("creating userspace wireguard tunnel: %w", err)
			endpointResult.FailurePhase = "wg_tunnel_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}
		endpointResult.WGTunnelOK = true

		tcpConn, err := tunnel.DialTCP("1.1.1.1:80", 10*time.Second)
		if err != nil {
			tunnel.Close()
			lastErr = fmt.Errorf("tcp probe failed: %w", err)
			endpointResult.FailurePhase = "tcp_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}
		endpointResult.TCPOK = true
		_ = tcpConn.Close()

		if err := tunnel.ProbeUDPDNS("1.1.1.1:53", 10*time.Second); err != nil {
			tunnel.Close()
			lastErr = fmt.Errorf("udp probe failed: %w", err)
			endpointResult.FailurePhase = "udp_ok"
			endpointResult.Detail = lastErr.Error()
			maybeUpdateBestFailure(&bestFailure, &bestFailureRank, endpointResult)
			continue
		}
		endpointResult.UDPOK = true
		endpointResult.LatencyMS = time.Since(tunnelStart).Milliseconds()
		endpointResult.Status = "success"
		endpointResult.FailurePhase = ""
		endpointResult.Detail = ""
		tunnel.Close()

		return marshalInspectResult(endpointResult)
	}

	if bestFailure.Detail == "" && lastErr != nil {
		bestFailure.Detail = lastErr.Error()
	}

	return marshalInspectResult(bestFailure)
}

func (c *Context) SaveInspectionResult(ctx context.Context, nodeAddr, source string, payload []byte, inspectErr error) error {
	store := c.Store()
	if store == nil {
		return fmt.Errorf("postgres store is not configured")
	}

	result := InspectResult{
		Status:       "failed",
		FailurePhase: "inspect_runtime",
		Timestamp:    time.Now().Unix(),
		Detail:       "inspection returned empty payload",
	}

	if len(payload) > 0 {
		decoded, err := decodeInspectResult(payload)
		if err != nil {
			result.FailurePhase = "result_parse"
			result.Detail = err.Error()
		} else {
			result = decoded
		}
	}

	if inspectErr != nil {
		if result.FailurePhase == "" {
			result.FailurePhase = "inspect_runtime"
		}
		if result.Detail == "" {
			result.Detail = inspectErr.Error()
		} else if !strings.Contains(result.Detail, inspectErr.Error()) {
			result.Detail = result.Detail + "; runtime_error=" + inspectErr.Error()
		}
		result.Status = "failed"
	}

	result.Detail = truncateString(result.Detail, maxDetailLength)
	if result.Status == "success" {
		payload = nil
	} else {
		payload = truncateBytes(payload, maxRawResultLength)
	}

	record := &database.HealthCheck{
		NodeAddr:       nodeAddr,
		Status:         result.Status,
		FailurePhase:   result.FailurePhase,
		ChainActive:    result.ChainActive,
		APIPortOpen:    result.APIPortOpen,
		SessionStarted: result.SessionStarted,
		HandshakeOK:    result.HandshakeOK,
		WGTunnelOK:     result.WGTunnelOK,
		TCPOK:          result.TCPOK,
		UDPOK:          result.UDPOK,
		LatencyMS:      result.LatencyMS,
		Price:          result.Price,
		EndpointUsed:   result.EndpointUsed,
		Wallet:         result.Wallet,
		Detail:         result.Detail,
		ObservedAt:     time.Unix(result.Timestamp, 0).UTC(),
		Source:         source,
		RawResult:      payload,
	}

	if record.ObservedAt.IsZero() || record.ObservedAt.Unix() <= 0 {
		record.ObservedAt = time.Now().UTC()
	}
	if len(record.RawResult) == 0 {
		if raw, err := marshalInspectResult(result); err == nil {
			record.RawResult = raw
		}
	}

	if err := store.SaveHealthCheck(ctx, record); err != nil {
		return fmt.Errorf("saving health check to postgres: %w", err)
	}

	return nil
}
