package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// AgentConfig configures a built-in coding agent for a box.
// Harness values (verified against the SDK's Agent enum):
// "claude-code", "codex", "opencode", "cursor".
type AgentConfig struct {
	Harness string
	Model   string // provider-prefixed, e.g. "opencode/claude-sonnet-4-6"
	APIKey  string // provider key; empty = use the key saved in the Upstash console
}

// Defaults applied when the UI doesn't specify them.
const (
	defaultBoxRuntime = "node"
	defaultHarness    = "opencode"
	defaultModel      = "openrouter/z-ai/glm-5.3-flash"
)

// defaultAgentConfig returns the agent defaults used for new boxes and for
// restores (snapshots do not store agent API keys, so it is passed again).
func defaultAgentConfig() *AgentConfig {
	return &AgentConfig{
		Harness: defaultHarness,
		Model:   defaultModel,
		APIKey:  os.Getenv("OPENROUTER_API_KEY"),
	}
}

// BoxClient is an Upstash Box API client. Base URL and endpoints verified
// against @upstash/box SDK source:
// https://github.com/upstash/box/blob/main/packages/sdk/src/client.ts
type BoxClient struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

func NewBoxClient() *BoxClient {
	return &BoxClient{
		BaseURL: "https://us-east-1.box.upstash.com",
		APIKey:  os.Getenv("UPSTASH_BOX_API_KEY"),
		// Box/snapshot provisioning can take minutes; give individual requests
		// room to finish.
		HTTPClient: &http.Client{Timeout: 5 * time.Minute},
	}
}

// doRequest generic request method, automatically adding authentication header.
func (c *BoxClient) doRequest(method, path string, body []byte) ([]byte, error) {
	url := c.BaseURL + path
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	// Confirmed authentication header.
	req.Header.Set("X-Box-Api-Key", c.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return respBody, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(respBody))
	}
	return respBody, nil
}

// CreateBox creates a new Box via POST /v2/box, then polls until provisioning
// finishes (the SDK does the same, up to 5 minutes).
// agent is optional (nil = no agent configured on the box).
func (c *BoxClient) CreateBox(runtime string, agent *AgentConfig) (map[string]interface{}, error) {
	payload := map[string]interface{}{
		"runtime": runtime, // "node", "python", "golang" etc. (alpine variants: "node-alpine", ...)
		// Other supported fields (snake_case): name, size ("small"|"medium"|"large"),
		// keep_alive, init_command, env_vars, ephemeral + ttl, labels
	}
	if agent != nil {
		// Wire format from the SDK's appendAgentConfigToBody: three flat fields.
		payload["agent"] = agent.Harness
		payload["model"] = agent.Model
		if agent.APIKey != "" {
			payload["agent_api_key"] = agent.APIKey
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	respBody, err := c.doRequest("POST", "/v2/box", body)
	if err != nil {
		return nil, err
	}

	var box map[string]interface{}
	if err := json.Unmarshal(respBody, &box); err != nil {
		return nil, err
	}
	return c.pollBoxUntilReady(box)
}

// CreateBoxFromSnapshot provisions a new box from a snapshot —
// POST /v2/box/from-snapshot, then the same polling as CreateBox.
// agent is optional (nil = inherit the snapshot's agent model; note the
// snapshot never stores the agent API key, so pass agent to set one).
func (c *BoxClient) CreateBoxFromSnapshot(snapshotID, name string, agent *AgentConfig) (map[string]interface{}, error) {
	payload := map[string]interface{}{
		"snapshot_id": snapshotID,
	}
	if name != "" {
		payload["name"] = name
	}
	if agent != nil {
		payload["agent"] = agent.Harness
		payload["model"] = agent.Model
		if agent.APIKey != "" {
			payload["agent_api_key"] = agent.APIKey
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	respBody, err := c.doRequest("POST", "/v2/box/from-snapshot", body)
	if err != nil {
		return nil, err
	}

	var box map[string]interface{}
	if err := json.Unmarshal(respBody, &box); err != nil {
		return nil, err
	}
	return c.pollBoxUntilReady(box)
}

// pollBoxUntilReady polls GET /v2/box/{id} until the box leaves "creating"
// (matches SDK: 5 min max, ~2s delay).
func (c *BoxClient) pollBoxUntilReady(box map[string]interface{}) (map[string]interface{}, error) {
	id, _ := box["id"].(string)
	if id == "" {
		return box, nil
	}

	deadline := time.Now().Add(5 * time.Minute)
	for {
		status, _ := box["status"].(string)
		if status != "creating" {
			if status == "error" {
				return box, fmt.Errorf("box creation failed (status: error)")
			}
			return box, nil
		}
		if time.Now().After(deadline) {
			return box, fmt.Errorf("box creation timed out (still creating)")
		}
		time.Sleep(2 * time.Second)

		box, err := c.GetBox(id)
		if err != nil {
			return box, err
		}
	}
}

// ListBoxes lists all Boxes — GET /v2/box (not /v2/boxes).
func (c *BoxClient) ListBoxes() ([]map[string]interface{}, error) {
	respBody, err := c.doRequest("GET", "/v2/box", nil)
	if err != nil {
		return nil, err
	}

	var result []map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// GetBox gets a single Box — GET /v2/box/{id}.
func (c *BoxClient) GetBox(id string) (map[string]interface{}, error) {
	respBody, err := c.doRequest("GET", "/v2/box/"+id, nil)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// DeleteBox deletes a Box — DELETE /v2/box/{id}.
// (Bulk delete is DELETE /v2/box with a JSON body {"ids": [...]}).
func (c *BoxClient) DeleteBox(id string) error {
	_, err := c.doRequest("DELETE", "/v2/box/"+id, nil)
	return err
}

// CreateSnapshot captures the box's state as a named snapshot —
// POST /v2/box/{boxID}/snapshots — then polls until the snapshot leaves
// "creating" (mirrors the SDK: 5 min max). There is no single-snapshot GET
// endpoint, so polling re-lists the box's snapshots and matches by id.
func (c *BoxClient) CreateSnapshot(boxID, name string) (map[string]interface{}, error) {
	body, err := json.Marshal(map[string]interface{}{"name": name})
	if err != nil {
		return nil, err
	}

	respBody, err := c.doRequest("POST", "/v2/box/"+boxID+"/snapshots", body)
	if err != nil {
		return nil, err
	}

	var snap map[string]interface{}
	if err := json.Unmarshal(respBody, &snap); err != nil {
		return nil, err
	}

	snapshotID, _ := snap["id"].(string)
	if snapshotID == "" {
		return snap, nil
	}

	deadline := time.Now().Add(5 * time.Minute)
	for {
		status, _ := snap["status"].(string)
		if status != "creating" {
			if status == "error" {
				return snap, fmt.Errorf("snapshot creation failed (status: error)")
			}
			return snap, nil
		}
		if time.Now().After(deadline) {
			return snap, fmt.Errorf("snapshot creation timed out (still creating)")
		}
		time.Sleep(2 * time.Second)

		snaps, err := c.ListSnapshots(boxID)
		if err != nil {
			return snap, err
		}
		for _, s := range snaps {
			if id, _ := s["id"].(string); id == snapshotID {
				snap = s
				break
			}
		}
	}
}

// ListSnapshots lists a box's snapshots — GET /v2/box/{boxID}/snapshots.
func (c *BoxClient) ListSnapshots(boxID string) ([]map[string]interface{}, error) {
	respBody, err := c.doRequest("GET", "/v2/box/"+boxID+"/snapshots", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		Snapshots []map[string]interface{} `json:"snapshots"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result.Snapshots, nil
}

// DeleteSnapshot deletes a snapshot — DELETE /v2/box/{boxID}/snapshots/{snapshotID}.
func (c *BoxClient) DeleteSnapshot(boxID, snapshotID string) error {
	_, err := c.doRequest("DELETE", "/v2/box/"+boxID+"/snapshots/"+snapshotID, nil)
	return err
}

// GetPublicURL exposes a port on a public URL — POST /v2/box/{boxID}/preview.
// A request to the URL resumes the box if it is paused and is held until the
// port is listening. One URL exists per port; creating again overwrites it,
// including any auth credentials.
func (c *BoxClient) GetPublicURL(boxID string, port int) (map[string]interface{}, error) {
	body, err := json.Marshal(map[string]interface{}{"port": port})
	if err != nil {
		return nil, err
	}

	respBody, err := c.doRequest("POST", "/v2/box/"+boxID+"/preview", body)
	if err != nil {
		return nil, err
	}

	var result map[string]interface{}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// ListPublicURLs lists a box's active public URLs — GET /v2/box/{boxID}/preview.
func (c *BoxClient) ListPublicURLs(boxID string) ([]map[string]interface{}, error) {
	respBody, err := c.doRequest("GET", "/v2/box/"+boxID+"/preview", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		Previews []map[string]interface{} `json:"previews"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return result.Previews, nil
}

// DeletePublicURL removes the public URL for a port —
// DELETE /v2/box/{boxID}/preview/{port}.
func (c *BoxClient) DeletePublicURL(boxID string, port int) error {
	_, err := c.doRequest("DELETE", "/v2/box/"+boxID+"/preview/"+strconv.Itoa(port), nil)
	return err
}
