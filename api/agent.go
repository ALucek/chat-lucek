package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Upstream timeouts for the agent service.
const (
	agentDialTimeout           = 10 * time.Second
	agentTLSTimeout            = 10 * time.Second
	agentResponseHeaderTimeout = 30 * time.Second
)

// agentClient streams runs from the agent service's /run SSE endpoint.
type agentClient struct {
	baseURL string
	candURL string // dev host routes here; empty falls back to baseURL
	http    *http.Client
	token   func(context.Context) (string, error) // nil = no auth (local http)
}

// candURLFor inserts the cand tag into the base host; local http is unchanged.
func candURLFor(base string) string {
	if !strings.HasPrefix(base, "https://") {
		return base
	}
	return strings.Replace(base, "https://", "https://cand---", 1)
}

// llmMessage is one conversation turn sent to the agent.
type llmMessage struct {
	ID      string `json:"id,omitempty"`
	Role    string `json:"role"`
	Content string `json:"content"`
}

// nodeFrame is a node announced by the agent's event log.
type nodeFrame struct {
	ID       string          `json:"id"`
	ParentID *string         `json:"parent_id"`
	Type     string          `json:"type"`
	Name     string          `json:"name,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
}

// runHandlers receives the agent's streamed node frames.
type runHandlers struct {
	onNode    func(nodeFrame)
	onDelta   func(id, text string)
	onNodeEnd func(id string, output json.RawMessage)
	onMeta    func(runID string)
}

// run POSTs history to /run and streams events; dev hits the candidate agent.
func (c *agentClient) run(ctx context.Context, msgs []llmMessage, threadID string, dev bool, h runHandlers) (tokenUsage, error) {
	var usage tokenUsage

	payload := map[string]any{"messages": msgs}
	if threadID != "" {
		payload["thread_id"] = threadID
	}
	url := c.baseURL
	if dev {
		payload["dev"] = true
		if c.candURL != "" {
			url = c.candURL
		}
	}
	reqBody, err := json.Marshal(payload)
	if err != nil {
		return usage, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/run", bytes.NewReader(reqBody))
	if err != nil {
		return usage, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != nil {
		tok, err := c.token(ctx)
		if err != nil {
			return usage, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return usage, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return usage, fmt.Errorf("agent: status %d", resp.StatusCode)
	}

	// SSE frames: "event: <type>\ndata: <json>\n\n".
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var event, data string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && event != "":
			if err := dispatchEvent(event, []byte(data), &usage, h); err != nil {
				return usage, err
			}
			if event == "end" {
				return usage, nil
			}
			event, data = "", ""
		}
	}
	if err := scanner.Err(); err != nil {
		return usage, err
	}
	return usage, io.ErrUnexpectedEOF
}

// dispatchEvent handles the agent's single-line JSON events.
func dispatchEvent(event string, data []byte, usage *tokenUsage, h runHandlers) error {
	if event == "usage" {
		return json.Unmarshal(data, usage)
	}
	var d struct {
		nodeFrame
		Text    string          `json:"text"`
		Output  json.RawMessage `json:"output"`
		RunID   string          `json:"langsmith_run_id"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	switch {
	case event == "node" && h.onNode != nil:
		h.onNode(d.nodeFrame)
	case event == "delta" && h.onDelta != nil:
		h.onDelta(d.ID, d.Text)
	case event == "node_end" && h.onNodeEnd != nil:
		h.onNodeEnd(d.ID, d.Output)
	case event == "meta" && h.onMeta != nil:
		h.onMeta(d.RunID)
	case event == "error":
		return fmt.Errorf("agent: %s", d.Message)
	}
	return nil
}

func newAgentHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: agentDialTimeout}).DialContext
	tr.TLSHandshakeTimeout = agentTLSTimeout
	tr.ResponseHeaderTimeout = agentResponseHeaderTimeout
	return &http.Client{Transport: tr} // no Timeout: would cut SSE
}
