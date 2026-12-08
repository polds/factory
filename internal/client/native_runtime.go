package client

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/polds/factory/internal/api"
)

// NativeRoleFile is one frozen role file. Bytes are content, not a grant.
type NativeRoleFile = api.NativeRoleFile

// NativePersona is one frozen roster entry.
type NativePersona = api.NativePersona

// NativeTreeRequest freezes a roster. Principal is not a field.
type NativeTreeRequest = api.NativeTreeRequest

// NativePublishRequest narrows issue key, title, body, and ref prefix.
// It has no repo. The repo comes from the definition.
type NativePublishRequest = api.NativePublishRequest

// NativeEvidenceRequest narrows the package and the mutation path.
// Sentinel and break come from the definition.
type NativeEvidenceRequest = api.NativeEvidenceRequest

// NativeTreeOpened is the pinned policy.
type NativeTreeOpened = api.NativeTreeOpened

// NativeDelegateRequest spawns one child.
type NativeDelegateRequest struct {
	Assignee       string     `json:"assignee"`
	IdempotencyKey string     `json:"idempotencyKey"`
	JoinPolicy     string     `json:"joinPolicy,omitempty"`
	ReserveCents   int64      `json:"reserveCents"`
	UsageDeadline  *time.Time `json:"usageDeadline,omitempty"`
}

// NativeDelegateResult is the one child for the key.
type NativeDelegateResult = api.NativeDelegateResult

// NativeActivateRequest starts one fenced execution.
type NativeActivateRequest = api.NativeActivateRequest

// NativeActivation is one fenced execution.
type NativeActivation = api.NativeActivation

// OpenNativeTree posts the frozen roster.
func (c *Client) OpenNativeTree(ctx context.Context, factoryUID, invocationID string, req NativeTreeRequest) (NativeTreeOpened, error) {
	var out NativeTreeOpened
	path := "/api/v1/factory/" + url.PathEscape(factoryUID) + "/invocations/" + url.PathEscape(invocationID) + "/native-tree"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}

// DelegateNative posts one child spawn.
func (c *Client) DelegateNative(ctx context.Context, factoryUID, taskID string, req NativeDelegateRequest) (NativeDelegateResult, error) {
	var out NativeDelegateResult
	path := nativeTaskPath(factoryUID, taskID) + "/delegate"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}

// ActivateNative claims one fenced activation.
func (c *Client) ActivateNative(ctx context.Context, factoryUID, taskID string, req NativeActivateRequest) (NativeActivation, error) {
	var out NativeActivation
	path := nativeTaskPath(factoryUID, taskID) + "/activate"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}

// NativeParkRequest records blockers and releases the worker slot.
type NativeParkRequest = api.NativeParkRequest

// NativeWakeRunRequest delivers input to a live task.
type NativeWakeRunRequest = api.NativeWakeRunRequest

// NativeWakeRunResult is how the wake was applied.
type NativeWakeRunResult = api.NativeWakeRunResult

// NativeJoinResult does not include a synthesized child.
type NativeJoinResult = api.NativeJoinResult

// NativeCompleteRequest marks the task succeeded or failed.
type NativeCompleteRequest struct {
	Failed bool `json:"failed"`
}

// ParkNative releases the slot and records blockers.
func (c *Client) ParkNative(ctx context.Context, factoryUID, taskID string, req NativeParkRequest) (NativeActivation, error) {
	var out NativeActivation
	path := nativeTaskPath(factoryUID, taskID) + "/park"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}

// JoinNative applies the frozen join edges. A parked parent with finished children resumes.
func (c *Client) JoinNative(ctx context.Context, factoryUID, taskID string) (NativeJoinResult, error) {
	var out NativeJoinResult
	path := nativeTaskPath(factoryUID, taskID) + "/join"
	err := c.doJSON(ctx, http.MethodPost, path, struct{}{}, &out, http.StatusOK)
	return out, err
}

// WakeNativeRun posts one durable wake. A completed task opens a linked run.
func (c *Client) WakeNativeRun(ctx context.Context, factoryUID, taskID string, req NativeWakeRunRequest) (NativeWakeRunResult, error) {
	var out NativeWakeRunResult
	path := nativeTaskPath(factoryUID, taskID) + "/wake-run"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}

// CompleteNative marks the task succeeded or failed.
func (c *Client) CompleteNative(ctx context.Context, factoryUID, taskID string, req NativeCompleteRequest) (NativeActivation, error) {
	var out NativeActivation
	path := nativeTaskPath(factoryUID, taskID) + "/complete"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusOK)
	return out, err
}
