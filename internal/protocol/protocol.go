package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
)

// AppVersion identifies the current RemoteAccess client release version.
const AppVersion = "1.0.0"

// Signaling Action Types
const (
	ActionRegister        = "register"
	ActionUnregister      = "unregister"
	ActionConnect         = "connect"
	ActionOffer           = "offer"
	ActionAnswer          = "answer"
	ActionCandidate       = "candidate"
	ActionData            = "data"
	ActionStatus          = "status"
	ActionError           = "error"
	ActionClose           = "close"
	ActionIncomingRequest = "incoming_request"
	ActionAccept          = "accept"
	ActionReject          = "reject"
	ActionUpdate          = "update"
	ActionPower           = "power"
	ActionBlockInput      = "block_input"
)

// SessionPermissions defines features permitted by the host during interactive attended sessions
type SessionPermissions struct {
	AllowInput bool `json:"allow_input"`
	AllowFiles bool `json:"allow_files"`
	AllowAudio bool `json:"allow_audio"`
}

// SignalingMessage represents a packet routed by the signaling relay server
type SignalingMessage struct {
	Action      string              `json:"action"`
	ID          string              `json:"id,omitempty"`
	Alias       string              `json:"alias,omitempty"`
	Monitors    int                 `json:"monitors,omitempty"`
	MAC         string              `json:"mac,omitempty"`
	IsAdmin      bool                `json:"is_admin,omitempty"`
	Version      string              `json:"version,omitempty"`
	OS           string              `json:"os,omitempty"`
	Passwordless bool                `json:"passwordless,omitempty"`
	TargetID     string              `json:"targetId,omitempty"`
	HostID      string              `json:"host_id,omitempty"`
	Password    string              `json:"password,omitempty"`
	SDP         string              `json:"sdp,omitempty"`
	Candidate   json.RawMessage     `json:"candidate,omitempty"`
	Payload     string              `json:"payload,omitempty"` // For WebSocket Relay fallback
	Status      string              `json:"status,omitempty"`
	Message     string              `json:"message,omitempty"`
	Blocked     bool                `json:"blocked,omitempty"`
	ClientIP    string              `json:"client_ip,omitempty"`
	Permissions *SessionPermissions `json:"permissions,omitempty"`
}

// Control Packet Types
const (
	TypeMouseMove     = "m"
	TypeMouseDown     = "md"
	TypeMouseUp       = "mu"
	TypeWheel         = "w"
	TypeKeyDown       = "kd"
	TypeKeyUp         = "ku"
	TypeClipboard     = "clip"
	TypeClipSync      = "clip_sync"
	TypePing          = "ping"
	TypePong          = "pong"
	TypeConfig        = "cfg"
	TypeMonitorSwitch = "mon_switch"
	TypeInitInfo      = "init_info"
	TypeChat          = "chat"
	TypeSysCommand    = "sys_cmd"
	TypeAuth          = "auth"
	TypeAuthOK        = "auth_ok"
	TypeAuthFail      = "auth_fail"
	TypeFileStart     = "file_start"
	TypeFileChunk     = "file_chunk"
	TypeFileEnd       = "file_end"
	TypeCursor        = "cursor"
	TypeCurtain       = "curtain"
	TypeAutoLock      = "autolock"
	TypeFSList        = "fs_list"
	TypeFSListResp    = "fs_list_resp"
	TypeFSDownload    = "fs_download"
	TypeFSDelete      = "fs_delete"
	TypeFSMkdir       = "fs_mkdir"
	TypeFSDrives      = "fs_drives"
	TypeFSOpResult    = "fs_op_result"
)

// FSItem represents a single file or directory in the file manager
type FSItem struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}

// ControlMessage represents mouse, keyboard, monitor, clipboard, chat, file system or system action command
type ControlMessage struct {
	Type      string   `json:"t"`
	X         float64  `json:"x,omitempty"`
	Y         float64  `json:"y,omitempty"`
	Button    int      `json:"b,omitempty"`
	DeltaY    int      `json:"dy,omitempty"`
	Key       string   `json:"k,omitempty"`
	Code      string   `json:"c,omitempty"`
	KeyCode   int      `json:"kc,omitempty"`
	Text      string   `json:"text,omitempty"`
	Command   string   `json:"cmd,omitempty"`
	Block     bool     `json:"block,omitempty"`
	Time      float64  `json:"ts,omitempty"`
	Quality   int      `json:"q,omitempty"`
	FPS       int      `json:"fps,omitempty"`
	Monitor   int      `json:"mon,omitempty"`
	ActiveMon int      `json:"active_mon,omitempty"`
	Sender    string   `json:"sender,omitempty"`
	Password  string   `json:"pwd,omitempty"`
	FileName  string   `json:"file_name,omitempty"`
	FileSize  int64    `json:"file_size,omitempty"`
	DestDir   string   `json:"dest_dir,omitempty"`
	Path      string   `json:"path,omitempty"`
	Drives    []string `json:"drives,omitempty"`
	Items     []FSItem `json:"items,omitempty"`
	Status    string   `json:"status,omitempty"`
	Chunk     string   `json:"chunk,omitempty"`
	Seq       int      `json:"seq,omitempty"`
	TotalSeqs int      `json:"total_seqs,omitempty"`
	Alt       bool     `json:"alt,omitempty"`
	Ctrl      bool     `json:"ctrl,omitempty"`
	Shift     bool     `json:"shift,omitempty"`
	Meta      bool     `json:"meta,omitempty"`
}

// EncodeVideoChunk prepends an 8-byte header [uint32 frameID, uint16 chunkIndex, uint16 totalChunks] to the chunk payload
func EncodeVideoChunk(frameID uint32, chunkIdx, totalChunks uint16, payload []byte) []byte {
	buf := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], frameID)
	binary.BigEndian.PutUint16(buf[4:6], chunkIdx)
	binary.BigEndian.PutUint16(buf[6:8], totalChunks)
	copy(buf[8:], payload)
	return buf
}

// DecodeVideoChunk extracts the 8-byte header and payload from a video packet
func DecodeVideoChunk(data []byte) (frameID uint32, chunkIdx, totalChunks uint16, payload []byte, err error) {
	if len(data) < 8 {
		return 0, 0, 0, nil, fmt.Errorf("packet too short (%d bytes, minimum 8)", len(data))
	}
	frameID = binary.BigEndian.Uint32(data[0:4])
	chunkIdx = binary.BigEndian.Uint16(data[4:6])
	totalChunks = binary.BigEndian.Uint16(data[6:8])
	payload = data[8:]
	return frameID, chunkIdx, totalChunks, payload, nil
}
