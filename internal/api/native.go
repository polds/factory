package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

const maxNativeWait = 30 * time.Second

// NativeBackend is the native task, inbox, and wake surface.
// A Backend that does not implement it answers 404. These routes do not
// start executions or advertise native dispatch.
type NativeBackend interface {
	CreateNativeTask(ctx context.Context, factoryUID string, req NativeTaskRequest) (NativeTask, error)
	GetNativeTask(ctx context.Context, factoryUID, taskID string) (NativeTask, error)
	CommentNativeTask(ctx context.Context, factoryUID, taskID string, req NativeCommentRequest) (NativeEventResult, error)
	AssignNativeTask(ctx context.Context, factoryUID, taskID string, req NativeAssignRequest) (NativeEventResult, error)
	ReadNativeInbox(ctx context.Context, factoryUID string, q NativeInboxQuery) (NativeInboxPage, error)
	ApplyNativeMessage(ctx context.Context, factoryUID, taskID, messageID string) (NativeApplyResult, error)
	AckNativeDelivery(ctx context.Context, factoryUID, taskID, deliveryID string) (NativeAckResult, error)
	RedeliverNativeMessage(ctx context.Context, factoryUID, taskID, messageID string) (NativeRedelivery, error)
	ClaimNativeInbox(ctx context.Context, factoryUID, taskID, holder string) (NativeClaim, error)
	GetNativeClaim(ctx context.Context, factoryUID, taskID string) (NativeClaim, error)
	GetNativeWake(ctx context.Context, factoryUID, taskID string) (NativeWake, error)
	ReadNativeOutbox(ctx context.Context, factoryUID, invocationID string, after int64, limit int) (NativeOutboxPage, error)
}

// NativeTaskRequest creates one task. Principal is not a body field.
type NativeTaskRequest struct {
	InvocationID string   `json:"invocationId"`
	ParentTaskID string   `json:"parentTaskId,omitempty"`
	Assignee     string   `json:"assignee"`
	BlockerIDs   []string `json:"blockerIds,omitempty"`
	ActivationID string   `json:"activationId,omitempty"`
	ExecutionID  string   `json:"executionId,omitempty"`
	BudgetScope  string   `json:"budgetScope,omitempty"`
}

// NativeTask is the wire task. LinearIssue is always null.
type NativeTask struct {
	ID           string   `json:"id"`
	TaskRef      string   `json:"taskRef"`
	FactoryID    string   `json:"factoryId"`
	InvocationID string   `json:"invocationId"`
	ParentTaskID string   `json:"parentTaskId,omitempty"`
	Assignee     string   `json:"assignee"`
	BlockerIDs   []string `json:"blockerIds"`
	ActivationID string   `json:"activationId,omitempty"`
	ExecutionID  string   `json:"executionId,omitempty"`
	Status       string   `json:"status"`
	BudgetScope  string   `json:"budgetScope,omitempty"`
	LinearIssue  *string  `json:"linearIssue"`
}

// NativeCommentRequest is a comment or a mention. Mention does not wake.
type NativeCommentRequest struct {
	Body string `json:"body"`
	Kind string `json:"kind,omitempty"`
}

// NativeAssignRequest routes the task to a new assignee and records a wake.
type NativeAssignRequest struct {
	Assignee string `json:"assignee"`
}

// NativeEventResult is the committed ledger position.
type NativeEventResult struct {
	LedgerSeq   int64  `json:"ledgerSeq"`
	MessageID   string `json:"messageId"`
	DeliveryID  string `json:"deliveryId,omitempty"`
	WakePending bool   `json:"wakePending"`
}

// NativeInboxQuery is the inbox read. Wait long-polls and does not ack.
type NativeInboxQuery struct {
	Assignee string
	Cursor   string
	Limit    int
	Wait     time.Duration
}

// NativeInboxPage is one opaque cursor page.
type NativeInboxPage struct {
	Deliveries []NativeDelivery `json:"deliveries"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

// NativeDelivery is one inbox projection row.
type NativeDelivery struct {
	DeliveryID   string `json:"deliveryId"`
	MessageID    string `json:"messageId"`
	InvocationID string `json:"invocationId"`
	TaskID       string `json:"taskId"`
	Assignee     string `json:"assignee"`
	Body         string `json:"body"`
	Kind         string `json:"kind"`
	LedgerSeq    int64  `json:"ledgerSeq"`
}

// NativeApplyResult reports whether this call inserted the durable apply.
type NativeApplyResult struct {
	MessageID string `json:"messageId"`
	TaskID    string `json:"taskId"`
	Applied   bool   `json:"applied"`
}

// NativeAckResult is an explicit ack. Duplicate means the row already existed.
type NativeAckResult struct {
	DeliveryID string `json:"deliveryId"`
	MessageID  string `json:"messageId"`
	TaskID     string `json:"taskId"`
	Duplicate  bool   `json:"duplicate"`
}

// NativeRedelivery is a new delivery of an existing message.
type NativeRedelivery struct {
	DeliveryID string `json:"deliveryId"`
	MessageID  string `json:"messageId"`
	TaskID     string `json:"taskId"`
}

// NativeClaim is the inbox fence.
type NativeClaim struct {
	TaskID   string `json:"taskId"`
	Holder   string `json:"holder"`
	Fence    int64  `json:"fence"`
	Accepted bool   `json:"accepted"`
}

// NativeWake is the pending coalesced wake. It does not start an execution.
type NativeWake struct {
	TaskID        string `json:"taskId"`
	Assignee      string `json:"assignee"`
	Reason        string `json:"reason"`
	Pending       bool   `json:"pending"`
	CoalesceCount int64  `json:"coalesceCount"`
}

// NativeOutboxPage is a ledger-ordered outbox replay page.
type NativeOutboxPage struct {
	Records []NativeOutboxRecord `json:"records"`
}

// NativeOutboxRecord is one committed outbox row.
type NativeOutboxRecord struct {
	LedgerSeq int64           `json:"ledgerSeq"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
}

func (h *handler) registerNative(m *http.ServeMux) {
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks", h.withAPIKey(h.handleCreateNativeTask))
	m.HandleFunc("GET /api/v1/factory/{uid}/native-tasks/{taskID}", h.withAPIKey(h.handleGetNativeTask))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/comments", h.withAPIKey(h.handleCommentNativeTask))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/assign", h.withAPIKey(h.handleAssignNativeTask))
	m.HandleFunc("GET /api/v1/factory/{uid}/native-inbox", h.withAPIKey(h.handleReadNativeInbox))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/messages/{messageID}/apply", h.withAPIKey(h.handleApplyNativeMessage))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/deliveries/{deliveryID}/ack", h.withAPIKey(h.handleAckNativeDelivery))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/messages/{messageID}/redeliver", h.withAPIKey(h.handleRedeliverNativeMessage))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/claim", h.withAPIKey(h.handleClaimNativeInbox))
	m.HandleFunc("GET /api/v1/factory/{uid}/native-tasks/{taskID}/claim", h.withAPIKey(h.handleGetNativeClaim))
	m.HandleFunc("GET /api/v1/factory/{uid}/native-tasks/{taskID}/wake", h.withAPIKey(h.handleGetNativeWake))
	m.HandleFunc("GET /api/v1/factory/{uid}/invocations/{invocationID}/outbox", h.withAPIKey(h.handleReadNativeOutbox))
	m.HandleFunc("POST /api/v1/factory/{uid}/invocations/{invocationID}/native-tree", h.withAPIKey(h.handleOpenNativeTree))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/delegate", h.withAPIKey(h.handleDelegateNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/activate", h.withAPIKey(h.handleActivateNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/park", h.withAPIKey(h.handleParkNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/wake-run", h.withAPIKey(h.handleWakeNativeRun))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/join", h.withAPIKey(h.handleJoinNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/cancel-subtree", h.withAPIKey(h.handleCancelNativeSubtree))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/pause-subtree", h.withAPIKey(h.handlePauseNativeSubtree))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/board-resume", h.withAPIKey(h.handleBoardResumeNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/native-tasks/{taskID}/complete", h.withAPIKey(h.handleCompleteNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/invocations/{invocationID}/budget/reserve", h.withAPIKey(h.handleReserveNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/invocations/{invocationID}/budget/settle", h.withAPIKey(h.handleSettleNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/invocations/{invocationID}/budget/admit", h.withAPIKey(h.handleAdmitNative))
	m.HandleFunc("POST /api/v1/factory/{uid}/budget/ceiling", h.withAPIKey(h.handleAuthorizeNativeCeiling))
	m.HandleFunc("GET /api/v1/factory/{uid}/native-trees", h.withAPIKey(h.handleListNativeTrees))
	m.HandleFunc("GET /api/v1/factory/{name}/budget", h.withAPIKey(h.handleGetFactoryBudget))
}

func (h *handler) nativeBackend(w http.ResponseWriter) (NativeBackend, bool) {
	nb, ok := h.backend.(NativeBackend)
	if !ok {
		writeProblem(w, http.StatusNotFound, "not found")
		return nil, false
	}
	return nb, true
}

// decodeNativeCall checks the backend, decodes the body into Req, then calls method.
// p1 and p2 are path names, read in that order after the body is accepted.
// The backend check runs before the body is read.
func decodeNativeCall[B, Req, Out any](h *handler, w http.ResponseWriter, r *http.Request, backend func(http.ResponseWriter) (B, bool), status int, method func(B, context.Context, string, string, Req) (Out, error), p1, p2 string) {
	b, ok := backend(w)
	if !ok {
		return
	}
	var req Req
	if !decodeNative(w, r, &req) {
		return
	}
	out, err := method(b, r.Context(), r.PathValue(p1), r.PathValue(p2), req)
	if err != nil {
		h.writeNativeErr(w, err)
		return
	}
	writeJSON(w, status, out)
}

// callNative checks the backend, optionally rejects a body, then calls method and writes the result.
// guard is rejectNativeBody, or nil when the handler reads no body. The backend check runs first.
// Path values and nil-slice normalization stay in method, which runs only after guard accepts.
func callNative[B, Out any](h *handler, w http.ResponseWriter, r *http.Request, backend func(http.ResponseWriter) (B, bool), guard func(http.ResponseWriter, *http.Request) bool, status int, method func(B, *http.Request) (Out, error)) {
	b, ok := backend(w)
	if !ok {
		return
	}
	if guard != nil && !guard(w, r) {
		return
	}
	out, err := method(b, r)
	if err != nil {
		h.writeNativeErr(w, err)
		return
	}
	writeJSON(w, status, out)
}

func (h *handler) handleCreateNativeTask(w http.ResponseWriter, r *http.Request) {
	nb, ok := h.nativeBackend(w)
	if !ok {
		return
	}
	var req NativeTaskRequest
	if !decodeNative(w, r, &req) {
		return
	}
	task, err := nb.CreateNativeTask(r.Context(), r.PathValue("uid"), req)
	if err != nil {
		h.writeNativeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (h *handler) handleGetNativeTask(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, nil, http.StatusOK, h.getNativeTask)
}

func (h *handler) getNativeTask(nb NativeBackend, r *http.Request) (NativeTask, error) {
	return nb.GetNativeTask(r.Context(), r.PathValue("uid"), r.PathValue("taskID"))
}

func (h *handler) handleCommentNativeTask(w http.ResponseWriter, r *http.Request) {
	decodeNativeCall(h, w, r, h.nativeBackend, http.StatusCreated, NativeBackend.CommentNativeTask, "uid", "taskID")
}

func (h *handler) handleAssignNativeTask(w http.ResponseWriter, r *http.Request) {
	decodeNativeCall(h, w, r, h.nativeBackend, http.StatusOK, NativeBackend.AssignNativeTask, "uid", "taskID")
}

func (h *handler) handleReadNativeInbox(w http.ResponseWriter, r *http.Request) {
	nb, ok := h.nativeBackend(w)
	if !ok {
		return
	}
	q, err := nativeInboxQuery(r)
	if err != nil {
		writeProblemReason(w, http.StatusBadRequest, "input_invalid")
		return
	}
	page, err := nb.ReadNativeInbox(r.Context(), r.PathValue("uid"), q)
	if err != nil {
		h.writeNativeErr(w, err)
		return
	}
	if page.Deliveries == nil {
		page.Deliveries = []NativeDelivery{}
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) handleApplyNativeMessage(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, rejectNativeBody, http.StatusOK, h.applyNativeMessage)
}

func (h *handler) applyNativeMessage(nb NativeBackend, r *http.Request) (NativeApplyResult, error) {
	return nb.ApplyNativeMessage(r.Context(), r.PathValue("uid"), r.PathValue("taskID"), r.PathValue("messageID"))
}

func (h *handler) handleAckNativeDelivery(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, rejectNativeBody, http.StatusOK, h.ackNativeDelivery)
}

func (h *handler) ackNativeDelivery(nb NativeBackend, r *http.Request) (NativeAckResult, error) {
	return nb.AckNativeDelivery(r.Context(), r.PathValue("uid"), r.PathValue("taskID"), r.PathValue("deliveryID"))
}

func (h *handler) handleRedeliverNativeMessage(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, rejectNativeBody, http.StatusCreated, h.redeliverNativeMessage)
}

func (h *handler) redeliverNativeMessage(nb NativeBackend, r *http.Request) (NativeRedelivery, error) {
	return nb.RedeliverNativeMessage(r.Context(), r.PathValue("uid"), r.PathValue("taskID"), r.PathValue("messageID"))
}

func (h *handler) handleClaimNativeInbox(w http.ResponseWriter, r *http.Request) {
	decodeNativeCall(h, w, r, h.nativeBackend, http.StatusOK, h.claimNativeInbox, "uid", "taskID")
}

func (h *handler) claimNativeInbox(nb NativeBackend, ctx context.Context, uid, taskID string, req struct {
	Holder string `json:"holder"`
}) (NativeClaim, error) {
	return nb.ClaimNativeInbox(ctx, uid, taskID, req.Holder)
}

func (h *handler) handleGetNativeClaim(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, nil, http.StatusOK, h.getNativeClaim)
}

func (h *handler) getNativeClaim(nb NativeBackend, r *http.Request) (NativeClaim, error) {
	return nb.GetNativeClaim(r.Context(), r.PathValue("uid"), r.PathValue("taskID"))
}

func (h *handler) handleGetNativeWake(w http.ResponseWriter, r *http.Request) {
	callNative(h, w, r, h.nativeBackend, nil, http.StatusOK, h.getNativeWake)
}

func (h *handler) getNativeWake(nb NativeBackend, r *http.Request) (NativeWake, error) {
	return nb.GetNativeWake(r.Context(), r.PathValue("uid"), r.PathValue("taskID"))
}

func (h *handler) handleReadNativeOutbox(w http.ResponseWriter, r *http.Request) {
	nb, ok := h.nativeBackend(w)
	if !ok {
		return
	}
	after, limit, err := nativeOutboxQuery(r)
	if err != nil {
		writeProblemReason(w, http.StatusBadRequest, "input_invalid")
		return
	}
	page, err := nb.ReadNativeOutbox(r.Context(), r.PathValue("uid"), r.PathValue("invocationID"), after, limit)
	if err != nil {
		h.writeNativeErr(w, err)
		return
	}
	if page.Records == nil {
		page.Records = []NativeOutboxRecord{}
	}
	writeJSON(w, http.StatusOK, page)
}

func nativeInboxQuery(r *http.Request) (NativeInboxQuery, error) {
	q := r.URL.Query()
	var out NativeInboxQuery
	out.Assignee = q.Get("assignee")
	out.Cursor = q.Get("cursor")
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return NativeInboxQuery{}, err
		}
		out.Limit = n
	}
	if raw := q.Get("waitMs"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return NativeInboxQuery{}, errors.New("wait")
		}
		out.Wait = time.Duration(n) * time.Millisecond
		if out.Wait > maxNativeWait {
			return NativeInboxQuery{}, errors.New("wait")
		}
	}
	return out, nil
}

func nativeOutboxQuery(r *http.Request) (int64, int, error) {
	q := r.URL.Query()
	var after int64
	if raw := q.Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return 0, 0, err
		}
		after = n
	}
	var limit int
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, err
		}
		limit = n
	}
	return after, limit, nil
}

func decodeNative(w http.ResponseWriter, r *http.Request, dest any) bool {
	body, err := readLimited(w, r.Body, maxBodyBytes)
	if err != nil {
		writeReadErr(w, err)
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		writeProblemReason(w, http.StatusBadRequest, "input_invalid")
		return false
	}
	return true
}

func rejectNativeBody(w http.ResponseWriter, r *http.Request) bool {
	body, err := readLimited(w, r.Body, maxBodyBytes)
	if err != nil {
		writeReadErr(w, err)
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	var extra map[string]json.RawMessage
	if err := json.Unmarshal(body, &extra); err != nil || len(extra) > 0 {
		writeProblemReason(w, http.StatusBadRequest, "input_invalid")
		return false
	}
	return true
}

func (h *handler) writeNativeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeProblem(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrNativeClaimFenced):
		writeProblemReason(w, http.StatusConflict, "claim_fenced")
	case errors.Is(err, ErrNativeInput):
		writeProblemReason(w, http.StatusBadRequest, "input_invalid")
	case errors.Is(err, ErrNativePrincipal):
		writeProblemReason(w, http.StatusForbidden, "principal_rejected")
	case errors.Is(err, ErrNativeNotApplied):
		writeProblemReason(w, http.StatusConflict, "not_applied")
	case errors.Is(err, ErrNativeDelegation):
		writeProblemReason(w, http.StatusForbidden, "delegation_denied")
	case errors.Is(err, ErrNativeDepth):
		writeProblemReason(w, http.StatusConflict, "depth_exceeded")
	case errors.Is(err, ErrNativeSpawn):
		writeProblemReason(w, http.StatusConflict, "spawn_denied")
	case errors.Is(err, ErrNativeBudget):
		writeProblemReason(w, http.StatusConflict, "budget_exceeded")
	case errors.Is(err, ErrCeilingExceedsCap):
		writeProblem(w, http.StatusUnprocessableEntity, "ceiling exceeds factory cap")
	case errors.Is(err, ErrForbidden):
		writeProblem(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrNativeNoResurrect):
		writeProblemReason(w, http.StatusConflict, "cancelled_no_resurrect")
	default:
		h.writeBackendErr(w, err)
	}
}

var (
	// ErrNativeClaimFenced is a lost inbox claim.
	ErrNativeClaimFenced = errors.New("claim_fenced")
	// ErrNativeInput is a closed-schema or contract rejection.
	ErrNativeInput = errors.New("input_invalid")
	// ErrNativePrincipal is an ack principal that does not match the apply.
	ErrNativePrincipal = errors.New("principal_rejected")
	// ErrNativeNotApplied means ack ran before a durable apply.
	ErrNativeNotApplied = errors.New("not_applied")
)
