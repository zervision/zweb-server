// Package media 媒体/存储节点领域模型（E 切片）：zmedia-fusion（ZMF）统一节点。
//
// 一个 ZMF 进程是一个节点：node_id = <ip>_<server_id>，type 区分提供的角色：
//
//	media   仅流媒体（media-alone）
//	storage 仅存储（storage-alone）
//	all     流媒体 + 存储一体（media-storage-all）
//
// 节点由服务 hook 自注册，页面只改名+查看状态；secret 敏感字段永不出参。
package media

import "strings"

// 节点角色（zws_node.type），也是列表查询的角色过滤值。
const (
	NodeTypeMedia   = "media"
	NodeTypeStorage = "storage"
	NodeTypeAll     = "all"
)

// NormalizeNodeType 把部署模式/类型别名归一到 media/storage/all；无法识别返回空。
func NormalizeNodeType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "media", "media-alone", "zms":
		return NodeTypeMedia
	case "storage", "storage-alone", "zcs":
		return NodeTypeStorage
	case "all", "media-storage-all", "media_storage_all", "zmf":
		return NodeTypeAll
	default:
		return ""
	}
}

// NodeID 统一节点标识：`<ip>_<server_id>`。
// server_id 是进程实例标识，同一台机器上多实例（如媒体、存储分开部署）必须取不同值；
// ip 为空时退回 server_id 本身；server_id 为空时退回旧缺省 zcs_server（兼容旧版上报）。
func NodeID(ip, serverID string) string {
	ip = strings.TrimSpace(ip)
	sid := strings.TrimSpace(serverID)
	if ip == "" {
		return sid
	}
	if sid == "" {
		sid = "zcs_server"
	}
	return ip + "_" + sid
}

// Node 媒体/存储统一节点。
type Node struct {
	ID       int64  `json:"id"`
	NodeID   string `json:"nodeId"`
	ServerID string `json:"serverId"`
	// Type 节点角色：media / storage / all。
	Type string `json:"type"`
	// Mode 部署形态（media-alone / storage-alone / media-storage-all，展示/排障用）。
	Mode          string `json:"mode"`
	Name          string `json:"name"`
	IP            string `json:"ip"`
	HookIP        string `json:"hookIp"`
	Secret        string `json:"-"`
	HTTPPort      int    `json:"httpPort"`
	HTTPSSLPort   int    `json:"httpSslPort"`
	RTSPPort      int    `json:"rtspPort"`
	RTSPSSLPort   int    `json:"rtspSslPort"`
	RTMPPort      int    `json:"rtmpPort"`
	RTMPSSLPort   int    `json:"rtmpSslPort"`
	SRTPort       int    `json:"srtPort"`
	WebRTCPortMin int    `json:"webrtcPortMin"`
	WebRTCPortMax int    `json:"webrtcPortMax"`
	EnableRTSP    bool   `json:"enableRtsp"`
	EnableRTMP    bool   `json:"enableRtmp"`
	EnableHLS     bool   `json:"enableHls"`
	EnableSRT     bool   `json:"enableSrt"`
	EnableWebRTC  bool   `json:"enableWebrtc"`

	// 存储态（storage/all 节点上报，其余为 0）。
	CapacityGB int64 `json:"capacityGb"`
	UsedGB     int64 `json:"usedGb"`
	Slots      int   `json:"slots"`
	FreeSlots  int   `json:"freeSlots"`

	// 负载快照（心跳上报，选节点最小连接数用）：当前流数、观看者数、录制任务数。
	Streams     int `json:"streams"`
	Readers     int `json:"readers"`
	RecordTasks int `json:"recordTasks"`

	Version    string `json:"version"`
	Online     bool   `json:"online"`
	LastHB     int64  `json:"lastHb"`
	CreateTime string `json:"createTime"`
	UpdateTime string `json:"updateTime"`
}

// SupportsLive 是否能承载实时取流（直播 / 设备侧回放代理）：media、all。
func (n *Node) SupportsLive() bool {
	if n == nil {
		return false
	}
	return n.Type == NodeTypeMedia || n.Type == NodeTypeAll
}

// SupportsStorage 是否能承载云端存储（录制 / 云端回放）：storage、all。
func (n *Node) SupportsStorage() bool {
	if n == nil {
		return false
	}
	return n.Type == NodeTypeStorage || n.Type == NodeTypeAll
}

// StreamStat ZMS 上某一路流的运行态（看护器健康判定用）。
// BytesSpeed 为最近秒级码率；TotalBytes 为累计入流量（单调递增，适合判"流是否在进展"）。
// 注意：GopCount 是 GOP 环缓存当前个数（受 gop_target_gops 限制，会饱和），**不能**用来
// 判断"是否有新关键帧"——看护器请改用 TotalBytes 变化判进展。
type StreamStat struct {
	Stream     string  `json:"stream"`
	BytesSpeed int64   `json:"bytesSpeed"`
	TotalBytes int64   `json:"totalBytes"`
	GopCount   int64   `json:"gopCount"`
	VideoFps   float64 `json:"videoFps"`
	Readers    int     `json:"totalReaderCount"`
	AliveSec   int64   `json:"aliveSecond"`
	HasVideo   bool    `json:"video"`
	HasAudio   bool    `json:"audio"`
}

// Repository 节点仓储（统一节点表 zws_node）。
type Repository interface {
	UpsertNode(n *Node) (*Node, error)
	// GetNode 按主键取节点。
	GetNode(id int64) (*Node, error)
	// GetNodeByNodeID 按节点标识（<ip>_<server_id>）取节点；不存在返回 (nil, nil)。
	GetNodeByNodeID(nodeID string) (*Node, error)
	// ListNodes 按角色过滤：NodeTypeMedia→media/all，NodeTypeStorage→storage/all，空=全部。
	ListNodes(role string) ([]*Node, error)
	RenameNode(id int64, name string) error
	// DeleteNode 仅删除离线节点（条件删除，在线不删）；若节点带存储能力，连带删除其
	// 名下云端录像片段记录。返回是否真正删除。
	DeleteNode(id int64) (bool, error)

	// SweepNodesOffline 心跳超时置离线，返回置离线行数。
	SweepNodesOffline(cutoffMS int64) (int64, error)
}
