package tui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-face/internal/client"
)

type connectionState string

const (
	stateConnecting     connectionState = "connecting"
	stateAuthenticating connectionState = "authenticating"
	stateSynchronizing  connectionState = "synchronizing"
	stateReady          connectionState = "ready"
	stateOffline        connectionState = "offline"
)

type focusTarget int

const (
	focusChat focusTarget = iota
	focusActivity
	focusComposer
	focusOverlay
	focusModal
)

type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayConversations
	overlayActivity
	overlayPalette
	overlayHistory
	overlayHands
)

type activityTab int

const (
	tabApprovals activityTab = iota
	tabRuns
	tabTasks
	tabReports
	tabDelegations
	tabWorks
)

type responseState struct {
	Index       int
	Content     string
	NextOffset  int64
	Complete    bool
	Rendered    string
	RenderWidth int
}

type toolActivity struct {
	Key           string
	Ordinal       int64
	Tool          string
	ArgsDigest    string
	Args          *protocol.ToolArgsView
	Result        *protocol.ToolOutputView
	Progress      string
	ProgressSeq   int64
	AfterResponse int
	Success       bool
	Complete      bool
}

type chatState struct {
	RequestID   string
	UserText    string
	Sending     bool
	Accepted    bool
	Responses   map[int]*responseState
	Tools       []toolActivity
	LastSeq     int64
	Buffered    map[int64]protocol.FaceChatDelta
	Recovering  bool
	Terminal    bool
	Confirmed   bool
	Unconfirmed bool
	Status      protocol.FaceResultStatus
	Error       string
}

type runOutput struct {
	LastSeq int64
	Gap     bool
	Chunks  []protocol.FaceRunProgress
	Bytes   int
}

type taskLog struct {
	Offset    int64
	Data      string
	EOF       bool
	Truncated bool
	Loading   bool
	Hidden    bool
	Error     string
}

type taskResult struct {
	Blocks  []protocol.ToolResultBlock
	Loading bool
	Loaded  bool
	Error   string
}

type toolViewportState struct {
	ArgsOffset   int
	ResultOffset int
}

type conversationState struct {
	Summary           protocol.ConversationSummary
	Messages          map[int]protocol.FaceMessage
	ToolHistory       map[string]historicalTool
	Chats             map[string]*chatState
	ChatOrder         []string
	Approvals         map[string]protocol.ApprovalSummary
	Runs              map[string]protocol.RemoteRunSummary
	RunOutput         map[string]*runOutput
	Tasks             map[string]protocol.TaskSummary
	TaskLogs          map[string]*taskLog
	TaskResults       map[string]*taskResult
	Reports           reportTimeline
	Delegations       delegationTimeline
	Works             workTimeline
	Artifacts         map[string]protocol.ArtifactRef
	ArtifactOrder     []string
	RenderedMessages  map[int]renderedMessage
	ExpandedTool      string
	ToolViewports     map[string]toolViewportState
	PathReferences    map[string]protocol.FacePathReference
	SkillReferences   map[string]protocol.FaceSkillReference
	Draft             string
	History           inputHistory
	HasMore           bool
	NextBeforeSeq     int
	Paging            bool
	ToolNextCursor    string
	ToolPaging        bool
	HistoryGeneration uint64
	HistoryDetailMode protocol.FaceDetailMode
	ScrollOffset      int
	AtBottom          bool
	NewContent        bool
	Notice            string
	CompactStatus     protocol.FaceCompactStatus
	CompactKnown      bool
}

func newConversation(id string) *conversationState {
	return &conversationState{
		Summary:  protocol.ConversationSummary{ConversationID: id},
		Messages: make(map[int]protocol.FaceMessage), Chats: make(map[string]*chatState),
		ToolHistory: make(map[string]historicalTool),
		Approvals:   make(map[string]protocol.ApprovalSummary), Runs: make(map[string]protocol.RemoteRunSummary),
		RunOutput: make(map[string]*runOutput), Tasks: make(map[string]protocol.TaskSummary),
		TaskLogs: make(map[string]*taskLog), TaskResults: make(map[string]*taskResult),
		RenderedMessages: make(map[int]renderedMessage), ToolViewports: make(map[string]toolViewportState),
		PathReferences: make(map[string]protocol.FacePathReference), SkillReferences: make(map[string]protocol.FaceSkillReference),
		Artifacts: make(map[string]protocol.ArtifactRef),
		History:   newInputHistory(), AtBottom: true,
	}
}

type renderedMessage struct {
	Content string
	Width   int
	Value   string
}

func (c *conversationState) sortedMessages() []protocol.FaceMessage {
	result := make([]protocol.FaceMessage, 0, len(c.Messages))
	for _, message := range c.Messages {
		result = append(result, message)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Seq < result[j].Seq })
	return result
}

type pendingRequest struct {
	Operation      protocol.FaceOperation
	ConversationID string
	TargetID       string
	Mutation       bool
	Sent           bool
	Serial         uint64
	WorkTasks      [2]string
	WorkVersion    int64
	WorkFreshView  bool
}

type sendFlow struct {
	Text            string
	ChatRequestID   string
	ChatID          string
	ConversationID  string
	PathReferences  []protocol.FacePathReference
	SkillReferences []protocol.FaceSkillReference
	Delegation      *protocol.FaceDelegationAuthorization
}

type completionKind int

const (
	completionCommand completionKind = iota
	completionPath
	completionSkill
)

type completionQuery struct {
	Kind           completionKind
	Serial         uint64
	TokenStart     int
	TokenEnd       int
	Token          string
	Directory      string
	Prefix         string
	HandID         string
	ConversationID string
	DraftID        string
}

type cachedPathCompletion struct {
	Result    protocol.PathCompleteResult
	ExpiresAt time.Time
}

type selectionPanel int

const (
	selectionNone selectionPanel = iota
	selectionTimeline
	selectionActivity
)

type selectionPoint struct {
	X int
	Y int
}

type textSelection struct {
	Panel    selectionPanel
	Anchor   selectionPoint
	Cursor   selectionPoint
	Lines    []string
	Dragging bool
}

type toolRow struct {
	Key         string
	Line        int
	ArgsStart   int
	ArgsEnd     int
	ResultStart int
	ResultEnd   int
}

type approvalModal struct {
	Approval  protocol.ApprovalSummary
	Choice    int
	Resolving bool
}

// Model 是 Half-Pi Face 的单一 Bubble Tea 状态模型。
type Model struct {
	ctx                context.Context
	connector          client.Connector
	artifactDownloader client.ArtifactDownloader
	conn               client.Connection
	generation         uint64
	state              connectionState
	permanentError     bool
	retryAttempt       int
	retryAt            time.Time
	status             string

	width            int
	height           int
	layout           layout
	focus            focusTarget
	overlay          overlayKind
	overlayDraft     string
	modal            *approvalModal
	activityTab      activityTab
	selectedOverlay  int
	selectedActivity int
	activityDetail   bool
	selectedTimeline int
	selectedHand     int

	composer          textarea.Model
	chatViewport      viewport.Model
	activityViewport  viewport.Model
	conversations     map[string]*conversationState
	conversationOrder []string
	activeID          string
	localDraft        *conversationState
	hands             map[string]protocol.HandSummary

	pending              map[string]pendingRequest
	outgoingChats        map[string]*sendFlow
	flow                 *sendFlow
	features             map[protocol.FaceFeature]struct{}
	scopes               map[protocol.FaceScope]struct{}
	capabilitiesKnown    bool
	legacyCapabilities   bool
	capabilityFallback   bool
	limits               protocol.FaceProtocolLimits
	detailMode           protocol.FaceDetailMode
	syncCapabilities     bool
	syncConversations    bool
	reportPollGeneration uint64
	compactRequests      map[string]protocol.FaceConversationCompact

	completion       []Completion
	completionIndex  int
	completionQuery  completionQuery
	completionSerial uint64
	pathCache        map[string]cachedPathCompletion
	skillCache       map[string]protocol.SkillSummary
	draftID          string
	exitArmedUntil   time.Time
	exitArmSerial    uint64
	clearedDraft     string
	clearUndo        bool
	selection        *textSelection
	clipboardWrite   func(string) error
	toolRows         []toolRow
	historyQuery     string
	pickerQuery      string
	commands         *CommandRegistry
	idSource         func() (string, error)
}

func randomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
