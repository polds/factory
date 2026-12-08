package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/polds/factory/internal/api"
)

// NativeTaskRequest is the create body. The principal is the API key, not a field.
type NativeTaskRequest = api.NativeTaskRequest

// NativeTask is a native task. LinearIssue is null.
type NativeTask = api.NativeTask

// NativeCommentRequest is a comment or mention.
type NativeCommentRequest = api.NativeCommentRequest

// NativeAssignRequest routes the task to assignee.
type NativeAssignRequest = api.NativeAssignRequest

// NativeEventResult is the committed ledger position.
type NativeEventResult = api.NativeEventResult

// NativeInboxPage is one inbox page. NextCursor is opaque.
type NativeInboxPage = api.NativeInboxPage

// NativeDelivery is one projected delivery.
type NativeDelivery = api.NativeDelivery

// NativeApplyResult reports the durable apply.
type NativeApplyResult = api.NativeApplyResult

// NativeAckResult is an explicit ack.
type NativeAckResult = api.NativeAckResult

// NativeRedelivery is a new delivery of an existing message.
type NativeRedelivery = api.NativeRedelivery

// NativeClaim is the inbox fence.
type NativeClaim = api.NativeClaim

// NativeWake is a pending coalesced wake intent.
type NativeWake = api.NativeWake

// NativeOutboxPage replays committed outbox rows.
type NativeOutboxPage = api.NativeOutboxPage

// NativeOutboxRecord is one outbox row. Payload matches the API record.
type NativeOutboxRecord = api.NativeOutboxRecord

// CreateNativeTask posts a native task.
func (c *Client) CreateNativeTask(ctx context.Context, factoryUID string, req NativeTaskRequest) (NativeTask, error) {
	var out NativeTask
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/factory/"+url.PathEscape(factoryUID)+"/native-tasks", req, &out, http.StatusCreated)
	return out, err
}

// GetNativeTask reads one native task.
func (c *Client) GetNativeTask(ctx context.Context, factoryUID, taskID string) (NativeTask, error) {
	var out NativeTask
	path := "/api/v1/factory/" + url.PathEscape(factoryUID) + "/native-tasks/" + url.PathEscape(taskID)
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out, http.StatusOK)
	return out, err
}

// CommentNativeTask appends a comment or mention.
func (c *Client) CommentNativeTask(ctx context.Context, factoryUID, taskID string, req NativeCommentRequest) (NativeEventResult, error) {
	var out NativeEventResult
	path := "/api/v1/factory/" + url.PathEscape(factoryUID) + "/native-tasks/" + url.PathEscape(taskID) + "/comments"
	err := c.doJSON(ctx, http.MethodPost, path, req, &out, http.StatusCreated)
	return out, err
}

// AssignNativeTask routes the task to the assignee.
func (c *Client) AssignNativeTask(ctx context.Context, factoryUID, taskID, assignee string) (NativeEventResult, error) {
	var out NativeEventResult
	path := "/api/v1/factory/" + url.PathEscape(factoryUID) + "/native-tasks/" + url.PathEscape(taskID) + "/assign"
	err := c.doJSON(ctx, http.MethodPost, path, NativeAssignRequest{Assignee: assignee}, &out, http.StatusOK)
	return out, err
}

// ReadNativeInbox reads one assignee inbox. wait long-polls and does not ack.
func (c *Client) ReadNativeInbox(ctx context.Context, factoryUID, assignee, cursor string, limit int, wait time.Duration) (NativeInboxPage, error) {
	q := url.Values{}
	q.Set("assignee", assignee)
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if wait > 0 {
		q.Set("waitMs", strconv.FormatInt(wait.Milliseconds(), 10))
	}
	var out NativeInboxPage
	err := c.doJSONQuery(ctx, http.MethodGet, "/api/v1/factory/"+url.PathEscape(factoryUID)+"/native-inbox", q, nil, &out, http.StatusOK)
	return out, err
}

// ApplyNativeMessage records a durable apply.
func (c *Client) ApplyNativeMessage(ctx context.Context, factoryUID, taskID, messageID string) (NativeApplyResult, error) {
	var out NativeApplyResult
	path := nativeTaskPath(factoryUID, taskID) + "/messages/" + url.PathEscape(messageID) + "/apply"
	err := c.doJSON(ctx, http.MethodPost, path, struct{}{}, &out, http.StatusOK)
	return out, err
}

// AckNativeDelivery acknowledges one delivery.
func (c *Client) AckNativeDelivery(ctx context.Context, factoryUID, taskID, deliveryID string) (NativeAckResult, error) {
	var out NativeAckResult
	path := nativeTaskPath(factoryUID, taskID) + "/deliveries/" + url.PathEscape(deliveryID) + "/ack"
	err := c.doJSON(ctx, http.MethodPost, path, struct{}{}, &out, http.StatusOK)
	return out, err
}

// RedeliverNativeMessage creates a new delivery id for the message.
func (c *Client) RedeliverNativeMessage(ctx context.Context, factoryUID, taskID, messageID string) (NativeRedelivery, error) {
	var out NativeRedelivery
	path := nativeTaskPath(factoryUID, taskID) + "/messages/" + url.PathEscape(messageID) + "/redeliver"
	err := c.doJSON(ctx, http.MethodPost, path, struct{}{}, &out, http.StatusCreated)
	return out, err
}

// ClaimNativeInbox claims the inbox fence.
func (c *Client) ClaimNativeInbox(ctx context.Context, factoryUID, taskID, holder string) (NativeClaim, error) {
	var out NativeClaim
	path := nativeTaskPath(factoryUID, taskID) + "/claim"
	err := c.doJSON(ctx, http.MethodPost, path, map[string]string{"holder": holder}, &out, http.StatusOK)
	return out, err
}

// GetNativeClaim reads the current inbox fence.
func (c *Client) GetNativeClaim(ctx context.Context, factoryUID, taskID string) (NativeClaim, error) {
	var out NativeClaim
	path := nativeTaskPath(factoryUID, taskID) + "/claim"
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out, http.StatusOK)
	return out, err
}

// ReadNativeOutbox replays committed outbox rows, including payload.
func (c *Client) ReadNativeOutbox(ctx context.Context, factoryUID, invocationID string, after int64, limit int) (NativeOutboxPage, error) {
	q := url.Values{}
	if after > 0 {
		q.Set("after", strconv.FormatInt(after, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out NativeOutboxPage
	path := "/api/v1/factory/" + url.PathEscape(factoryUID) + "/invocations/" + url.PathEscape(invocationID) + "/outbox"
	err := c.doJSONQuery(ctx, http.MethodGet, path, q, nil, &out, http.StatusOK)
	return out, err
}

// GetNativeWake reads the pending wake intent.
func (c *Client) GetNativeWake(ctx context.Context, factoryUID, taskID string) (NativeWake, error) {
	var out NativeWake
	path := nativeTaskPath(factoryUID, taskID) + "/wake"
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out, http.StatusOK)
	return out, err
}

func nativeTaskPath(factoryUID, taskID string) string {
	return "/api/v1/factory/" + url.PathEscape(factoryUID) + "/native-tasks/" + url.PathEscape(taskID)
}
