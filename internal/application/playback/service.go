// Package playback 设备侧（NVR 本地存储等）录像查询与回放编排。
//
// 设计：业务层（record.deviceProvider）只依赖领域定义的 port.PlaybackDriver；
// 本包按接入协议注册驱动（GB28181 / ONVIF Profile G 已实现；SDK 插件为 P2 扩展），
// 并统一管理回放会话（起播/停止/媒体状态 121 自动回收）。
// 媒体面统一走 ZMS：GB 采用 OpenRTP + SIP INVITE，ONVIF 采用 RTSP 拉流代理，
// 流名统一 <设备内码>_<通道内码>_playback。
package playback

import (
	"context"
	"errors"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"zweb-server/internal/application/playurl"
	"zweb-server/internal/domain/channel"
	"zweb-server/internal/domain/device"
	domainmedia "zweb-server/internal/domain/media"
	"zweb-server/internal/domain/port"
	"zweb-server/internal/gbsip"
)

const (
	liveApp        = "live"
	defaultTimeout = 30 * time.Second // 设备侧录像检索超时
)

var (
	ErrNoMediaNode   = errors.New("无在线的媒体节点")
	ErrRecordTimeout = errors.New("设备录像查询超时")
)

// MediaClient ZMS 媒体节点控制面（infrastructure/mediaclient 适配）。
type MediaClient interface {
	OpenRTP(ctx context.Context, ip string, httpPort int, secret, app, stream string, tcpMode int) (int, error)
	CloseRTP(ctx context.Context, ip string, httpPort int, secret, app, stream string) error
	CloseStream(ctx context.Context, ip string, httpPort int, secret, app, stream string) error
	// AddStreamProxy 让媒体节点以 RTSP 拉流方式代理源流（插件 rtsp_url 回退），返回代理 key。
	AddStreamProxy(ctx context.Context, ip string, httpPort int, secret, app, stream, sourceURL string) (string, error)
	// AddReplayProxy 让媒体节点以 RTSP 拉流方式代理设备侧回放源（ONVIF Replay）。
	// fromMs/toMs 为期望起播/结束的绝对时间（epoch 毫秒），媒体节点据此在
	// RTSP SETUP/PLAY 里按 ONVIF Replay 规范定位（replay=1&range_from/range_to）。
	AddReplayProxy(ctx context.Context, ip string, httpPort int, secret, app, stream, sourceURL string, fromMs, toMs int64) (string, error)
	// DelStreamProxy 按代理 key 删除拉流代理。
	DelStreamProxy(ctx context.Context, ip string, httpPort int, secret, key string) error
	// StreamStats 返回 app 下各流运行态（判断代理是否已出流）。
	StreamStats(ctx context.Context, ip string, httpPort int, secret, app string) (map[string]domainmedia.StreamStat, error)
}

// GBPlaybacker GB28181 SIP 回放能力（gbsip.Manager 实现）。
type GBPlaybacker interface {
	Domain() string
	SendRecordInfoQuery(deviceID, channelID, startTime, endTime string) (string, <-chan *gbsip.RecordInfo, error)
	CancelRecordQuery(sn string)
	InvitePlayback(deviceID, channelGBID, sdpBody, ssrcCode, stream, streamMode, startTime, endTime string) error
	CloseInvite(stream string) error
}

// ONVIFPlaybacker ONVIF Profile G 回放能力（application/onvif.Service 实现）。
type ONVIFPlaybacker interface {
	SearchRecordings(ctx context.Context, deviceID int64, sourceToken string, fromMs, toMs int64) ([]port.DeviceRecording, error)
	ReplayURI(ctx context.Context, deviceID int64, recordingToken string) (string, error)
}

// PluginPush 插件推流目标（ZMS OpenRTP 分配的收流口）。
type PluginPush struct {
	SDPIP   string
	RTPPort int
	Mode    string
}

// PluginPlaybackSource 插件回放流源：rtp_push=已向 ZMS 推流；rtsp_url=给出 RTSP 地址。
type PluginPlaybackSource struct {
	Transport string
	RTSPURL   string
}

// PluginPlaybacker 插件回放能力（经 agent 反代调用插件 IPC，cmd/server 适配注入）。
// instanceID 为绑定记录的插件实例标识，deviceUID 为绑定外部标识（设备 UID），
// channelKey 为通道外部键（插件通道号）。
type PluginPlaybacker interface {
	QueryRecords(ctx context.Context, instanceID string, deviceID int64, deviceUID, channelKey, stream string, fromMs, toMs int64) ([]port.RecordedSegment, error)
	Start(ctx context.Context, instanceID string, deviceID int64, deviceUID, channelKey, stream string, startMs, endMs int64, push *PluginPush) (*PluginPlaybackSource, error)
	Stop(ctx context.Context, instanceID string, deviceID int64, deviceUID, channelKey, stream string) error
}

// Service 设备侧回放服务。
type Service struct {
	media  domainmedia.Repository
	zms    MediaClient
	gb     GBPlaybacker
	onvif  ONVIFPlaybacker
	plugin PluginPlaybacker

	recordTimeout time.Duration
	seq           atomic.Int64

	mu       sync.Mutex
	drivers  map[string]port.PlaybackDriver
	sessions map[string]*session // stream -> 回放会话
	// 正在起播中的流计数（stream -> 并发起播数）：拖动进度条时客户端 stop 与 start
	// 并发，stop 走到“无会话记录按流名兜底回收”路径时据此让路，不误关新起的流。
	starting map[string]int
	// 回放拉流代理 key（stream -> proxyKey）：会话异常丢失（进程重启/客户端崩溃没发
	// stop）时，stop 兜底回收仍能精确删掉 ZMS 上还活着的代理，避免拉流代理一直
	// 重连设备形成僵尸会话。
	proxyKeys map[string]string

	// ONVIF 录像检索缓存：起播时复用刚查到的 RecordingToken，不再重复走一遍
	// Recording Search（设备侧检索是秒级往返）。
	onvifRecMu sync.Mutex
	onvifRecs  map[string]onvifRecCache
}

// onvifRecCache 一次 ONVIF 录像检索的结果（按设备+视频源缓存）。
type onvifRecCache struct {
	recs      []port.DeviceRecording
	expiresAt time.Time
}

// session 一路设备侧回放会话（停止/121 回收时恢复上下文）。
type session struct {
	deviceID  int64
	gbDevice  string // GB 设备国标码（MediaStatus 无通道号，按设备匹配）
	channelID int64
	protocol  string
	stream    string
	proxyKey  string // ONVIF/插件：ZMS 拉流代理 key（停止时精确删除）
	node      domainmedia.Node
	// 插件会话恢复信息
	pluginInstID string
	pluginExtID  string
	pluginChKey  string
}

func NewService(media domainmedia.Repository, zms MediaClient) *Service {
	return &Service{
		media: media, zms: zms,
		recordTimeout: defaultTimeout,
		drivers:       make(map[string]port.PlaybackDriver),
		sessions:      make(map[string]*session),
		starting:      make(map[string]int),
		proxyKeys:     make(map[string]string),
		onvifRecs:     make(map[string]onvifRecCache),
	}
}

// SetGBPlaybacker 注入 GB28181 回放能力（SIP 未启用时可不注入）。
func (s *Service) SetGBPlaybacker(gb GBPlaybacker) {
	if gb == nil {
		return
	}
	s.drivers[device.ProtocolGB28181] = gbDriver{s: s, gb: gb}
	s.gb = gb
}

// SetONVIFPlaybacker 注入 ONVIF Profile G 回放能力（不注入则 ONVIF 设备回放返回不支持）。
func (s *Service) SetONVIFPlaybacker(pb ONVIFPlaybacker) {
	if pb == nil {
		return
	}
	s.drivers[device.ProtocolONVIF] = onvifDriver{s: s, pb: pb}
	s.onvif = pb
}

// SetPluginPlaybacker 注入 SDK 插件回放能力（仅 plugaccess 编译时由 main 注入）。
func (s *Service) SetPluginPlaybacker(pb PluginPlaybacker) {
	if pb == nil {
		return
	}
	s.drivers[device.ProtocolPlugin] = pluginDriver{s: s}
	s.plugin = pb
}

// ListRecords 设备侧录像检索（record.deviceProvider 调用）。
func (s *Service) ListRecords(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, fromMs, toMs int64) ([]port.RecordedSegment, error) {
	d, err := s.driver(b)
	if err != nil {
		return nil, err
	}
	return d.QueryRecords(ctx, ch, dev, b, port.RecordQuery{StartMs: fromMs, EndMs: toMs})
}

// StartPlayback 起播设备侧回放（record.deviceProvider 调用）。
func (s *Service) StartPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, startMs, endMs int64) (*port.PlaybackStream, error) {
	d, err := s.driver(b)
	if err != nil {
		return nil, err
	}
	if endMs <= startMs {
		return nil, errors.New("回放时间段无效")
	}
	stream := playbackStream(dev, ch)
	s.markStarting(stream, 1)
	defer s.markStarting(stream, -1)
	return d.StartPlayback(ctx, ch, dev, b, port.PlaybackRequest{StartMs: startMs, EndMs: endMs})
}

// markStarting 增减某路流的在途起播计数（delta 为 +1/-1）。
func (s *Service) markStarting(stream string, delta int) {
	if stream == "" {
		return
	}
	s.mu.Lock()
	if s.starting == nil {
		s.starting = make(map[string]int)
	}
	s.starting[stream] += delta
	if s.starting[stream] <= 0 {
		delete(s.starting, stream)
	}
	s.mu.Unlock()
}

// startingCount 返回某路流当前在途的起播数。
func (s *Service) startingCount(stream string) int {
	if stream == "" {
		return 0
	}
	s.mu.Lock()
	n := s.starting[stream]
	s.mu.Unlock()
	return n
}

// setProxyKey 记录某路流当前回放拉流代理 key。
func (s *Service) setProxyKey(stream, key string) {
	if stream == "" || key == "" {
		return
	}
	s.mu.Lock()
	if s.proxyKeys == nil {
		s.proxyKeys = make(map[string]string)
	}
	s.proxyKeys[stream] = key
	s.mu.Unlock()
}

// takeProxyKey 取出并清除某路流记录的拉流代理 key（没有则返回空串）。
func (s *Service) takeProxyKey(stream string) string {
	if stream == "" {
		return ""
	}
	s.mu.Lock()
	k := s.proxyKeys[stream]
	delete(s.proxyKeys, stream)
	s.mu.Unlock()
	return k
}

// StopPlayback 停止设备侧回放（幂等）。
func (s *Service) StopPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding) error {
	d, err := s.driver(b)
	if err != nil {
		return nil
	}
	return d.StopPlayback(ctx, ch, dev, b)
}

// HandleMediaStatus GB MediaStatus 通知：NotifyType=121 表示历史文件发送结束，回收该设备回放。
func (s *Service) HandleMediaStatus(deviceID, _ string, notifyType string) {
	if strings.TrimSpace(notifyType) != "121" || strings.TrimSpace(deviceID) == "" {
		return
	}
	s.mu.Lock()
	var stale []*session
	for k, sess := range s.sessions {
		if sess.gbDevice == deviceID {
			stale = append(stale, sess)
			delete(s.sessions, k)
		}
	}
	s.mu.Unlock()
	for _, sess := range stale {
		s.closeSession(context.Background(), sess)
	}
}

// closeSession 释放一路回放（各步尽力而为）。
func (s *Service) closeSession(ctx context.Context, sess *session) {
	if sess == nil {
		return
	}
	switch sess.protocol {
	case device.ProtocolGB28181:
		if gb := s.gb; gb != nil {
			_ = gb.CloseInvite(sess.stream)
		}
		if s.zms == nil {
			return
		}
		_ = s.zms.CloseRTP(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, liveApp, sess.stream)
		_ = s.zms.CloseStream(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, liveApp, sess.stream)
	case device.ProtocolONVIF:
		if s.zms == nil {
			return
		}
		if sess.proxyKey != "" {
			_ = s.zms.DelStreamProxy(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, sess.proxyKey)
		}
		s.takeProxyKey(sess.stream)
		_ = s.zms.CloseStream(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, liveApp, sess.stream)
	case device.ProtocolPlugin:
		if pb := s.plugin; pb != nil {
			_ = pb.Stop(ctx, sess.pluginInstID, sess.deviceID, sess.pluginExtID, sess.pluginChKey, sess.stream)
		}
		if s.zms == nil {
			return
		}
		if sess.proxyKey != "" {
			_ = s.zms.DelStreamProxy(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, sess.proxyKey)
		}
		s.takeProxyKey(sess.stream)
		_ = s.zms.CloseRTP(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, liveApp, sess.stream)
		_ = s.zms.CloseStream(ctx, sess.node.IP, sess.node.HTTPPort, sess.node.Secret, liveApp, sess.stream)
	}
}

func (s *Service) driver(b *device.Binding) (port.PlaybackDriver, error) {
	if b == nil {
		return nil, port.ErrPlaybackUnsupported
	}
	d, ok := s.drivers[strings.TrimSpace(b.Protocol)]
	if !ok {
		return nil, port.ErrPlaybackUnsupported
	}
	return d, nil
}

// pickNode 选在线流媒体节点（最小连接数 + 哈希打散）：
//   - 在线、具备流媒体能力（media/all）且 HTTP 端口有效；
//   - 节点负载取心跳上报流数与本进程回放会话数较大者，最小者优先；
//   - 并列按节点标识哈希稳定选择。
func (s *Service) pickNode() (*domainmedia.Node, error) {
	if s.media == nil {
		return nil, ErrNoMediaNode
	}
	nodes, err := s.media.ListNodes(domainmedia.NodeTypeMedia)
	if err != nil {
		return nil, err
	}
	sessions := make(map[int64]int, len(nodes))
	s.mu.Lock()
	for _, sess := range s.sessions {
		if sess != nil {
			sessions[sess.node.ID]++
		}
	}
	s.mu.Unlock()
	cand := make([]*domainmedia.Node, 0, len(nodes))
	for _, n := range nodes {
		if n != nil && n.Online && n.SupportsLive() && n.HTTPPort > 0 {
			cand = append(cand, n)
		}
	}
	if len(cand) == 0 {
		return nil, ErrNoMediaNode
	}
	load := func(n *domainmedia.Node) int {
		if n.Streams > sessions[n.ID] {
			return n.Streams
		}
		return sessions[n.ID]
	}
	sort.SliceStable(cand, func(i, j int) bool {
		li, lj := load(cand[i]), load(cand[j])
		if li != lj {
			return li < lj
		}
		return playbackNodeHash(cand[i].ID) < playbackNodeHash(cand[j].ID)
	})
	return cand[0], nil
}

func playbackNodeHash(nodeID int64) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("playback|"))
	_, _ = h.Write([]byte(strconv.FormatInt(nodeID, 10)))
	return h.Sum64()
}

// playbackStream 回放流标识：<设备内码>_<通道内码>_playback（与直播/录制流名区分）。
func playbackStream(dev *device.Device, ch *channel.Channel) string {
	d := strings.TrimSpace(dev.InternalCode)
	c := strings.TrimSpace(ch.InternalCode)
	if d == "" || c == "" {
		return ""
	}
	return d + "_" + c + "_playback"
}

// playURLs 设备侧回放地址由 playurl 统一生成（ZMS：rtsp/flv/hls，签名同直播）。
func playURLs(node domainmedia.Node, app, stream string) map[string]string {
	return playurl.StreamPlaybackURLs(playurl.Node{IP: node.IP, HTTPPort: node.HTTPPort, RTSPPort: node.RTSPPort}, app, stream)
}
