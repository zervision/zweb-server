package playback

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"zweb-server/internal/domain/channel"
	"zweb-server/internal/domain/device"
	"zweb-server/internal/domain/port"
	"zweb-server/internal/gbsip"
)

// gbPlaybackReadyTimeout GB28181 回放 INVITE 后等待设备推流到媒体节点出帧的上限。
const gbPlaybackReadyTimeout = 10 * time.Second

// gbDriver GB28181 设备侧录像查询/回放驱动。
// 流程：RecordInfo 检索 → OpenRTP 收流 → Playback INVITE（媒体落 ZMS，流名 *_playback）。
type gbDriver struct {
	s  *Service
	gb GBPlaybacker
}

func (d gbDriver) Protocol() string { return device.ProtocolGB28181 }

// QueryRecords 通过 RecordInfo 检索设备侧录像（GB/T 28181-2016 §A.2.6.7）。
func (d gbDriver) QueryRecords(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, q port.RecordQuery) ([]port.RecordedSegment, error) {
	devGB, chGB, err := gbIDs(dev, ch)
	if err != nil {
		return nil, err
	}
	if q.EndMs <= q.StartMs {
		return nil, errors.New("查询时间段无效")
	}
	sn, res, err := d.gb.SendRecordInfoQuery(devGB, chGB, gbXMLTime(q.StartMs), gbXMLTime(q.EndMs))
	if err != nil {
		return nil, err
	}
	timeout := d.s.recordTimeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	select {
	case info, ok := <-res:
		if !ok || info == nil {
			return nil, ErrRecordTimeout
		}
		return normalizeGBRecords(info.Items), nil
	case <-ctx.Done():
		d.gb.CancelRecordQuery(sn)
		return nil, ctx.Err()
	case <-time.After(timeout):
		d.gb.CancelRecordQuery(sn)
		return nil, ErrRecordTimeout
	}
}

// StartPlayback 起播设备侧回放：清理残留 → OpenRTP → INVITE（Playback）→ 返回 ZMS 地址。
func (d gbDriver) StartPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, req port.PlaybackRequest) (*port.PlaybackStream, error) {
	devGB, chGB, err := gbIDs(dev, ch)
	if err != nil {
		return nil, err
	}
	if d.s.zms == nil {
		return nil, errors.New("媒体客户端未配置")
	}
	node, err := d.s.pickNode()
	if err != nil {
		return nil, err
	}
	stream := playbackStream(dev, ch)
	if stream == "" {
		return nil, errors.New("设备或通道内码缺失")
	}
	// 同一通道/同名流先回收旧回放会话（发 BYE 关旧对话），再开新收流口。
	// 必须先于新 INVITE：新 INVITE 会覆盖会话表里同名的旧会话与对话，晚发的 BYE
	// 会打到新对话上，设备把刚起的新回放停掉（拖动进度条时表现为“回放流启动超时”）。
	d.s.mu.Lock()
	var stale []*session
	if old := d.s.sessions[stream]; old != nil {
		stale = append(stale, old)
		delete(d.s.sessions, stream)
	}
	for k, old := range d.s.sessions {
		if old.channelID == ch.ID {
			stale = append(stale, old)
			delete(d.s.sessions, k)
		}
	}
	d.s.mu.Unlock()
	for _, old := range stale {
		d.s.closeSession(context.Background(), old)
	}
	// 清理同名残留（上段未正常结束/设备仍推旧端口时，避免僵尸流占位）。
	_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
	_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)

	rtpPort, err := d.s.zms.OpenRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream, 0)
	if err != nil {
		return nil, fmt.Errorf("开启回放收流失败: %w", err)
	}
	ssrc := gbsip.PlaybackSSRC(d.gb.Domain(), int(d.s.seq.Add(1)))
	sdpStart, sdpEnd := gbSDPTime(req.StartMs), gbSDPTime(req.EndMs)
	sdp := gbsip.BuildPlaybackSDP(devGB, chGB, node.IP, rtpPort, ssrc, "UDP", sdpStart, sdpEnd)
	if err := d.gb.InvitePlayback(devGB, chGB, sdp, ssrc, stream, "UDP", sdpStart, sdpEnd); err != nil {
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		return nil, fmt.Errorf("发起回放失败: %w", err)
	}

	// INVITE 发出后设备要开录像、搜槽位才会推首包，这期间 ZMS 上同名流还没有轨道，
	// 客户端这时来 DESCRIBE 会收到 404。等媒体节点真正出流后再把地址交出去。
	if err := d.s.waitStream(ctx, *node, stream, gbPlaybackReadyTimeout); err != nil {
		_ = d.gb.CloseInvite(stream)
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		return nil, err
	}

	sess := &session{
		deviceID: dev.ID, gbDevice: devGB, channelID: ch.ID,
		protocol: device.ProtocolGB28181, stream: stream, node: *node,
	}
	d.s.mu.Lock()
	d.s.sessions[stream] = sess
	d.s.mu.Unlock()
	return &port.PlaybackStream{URLs: playURLs(*node, liveApp, stream), SessionID: stream}, nil
}

// StopPlayback 停止设备侧回放（幂等）。
func (d gbDriver) StopPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding) error {
	stream := playbackStream(dev, ch)
	if stream == "" {
		return nil
	}
	d.s.mu.Lock()
	sess := d.s.sessions[stream]
	delete(d.s.sessions, stream)
	d.s.mu.Unlock()
	if sess != nil {
		d.s.closeSession(ctx, sess)
		return nil
	}
	// 同名流正在起播（拖动进度条的 stop 与 start 并发）：stop 语义上是关旧会话，
	// 这里不能按流名去关，否则会把刚发出去的新 INVITE/收流口一起关掉。
	if d.s.startingCount(stream) > 0 {
		return nil
	}
	// 无会话记录（进程重启等）：尽力回收。
	_ = d.gb.CloseInvite(stream)
	if node, err := d.s.pickNode(); err == nil && d.s.zms != nil {
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
	}
	return nil
}

// gbIDs 取设备/通道国标编码（设备码优先取 device.gb_code，回退绑定外部标识）。
func gbIDs(dev *device.Device, ch *channel.Channel) (string, string, error) {
	devGB := ""
	if dev != nil {
		devGB = strings.TrimSpace(dev.GBCode)
	}
	chGB := ""
	if ch != nil {
		chGB = strings.TrimSpace(ch.GBCode)
	}
	if devGB == "" || chGB == "" {
		return "", "", errors.New("设备或通道缺少国标编码")
	}
	return devGB, chGB, nil
}

// normalizeGBRecords 设备返回条目 → 归一化片段：过滤非法时间、按开始时间升序。
func normalizeGBRecords(items []gbsip.RecordItem) []port.RecordedSegment {
	out := make([]port.RecordedSegment, 0, len(items))
	for _, it := range items {
		st, ok1 := parseGBTime(it.StartTime)
		et, ok2 := parseGBTime(it.EndTime)
		if !ok1 || !ok2 || et <= st {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(it.FileSize), 10, 64)
		out = append(out, port.RecordedSegment{
			StartMs: st, EndMs: et, DurationMs: et - st, SizeBytes: size,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartMs < out[j].StartMs })
	return out
}

// gbXMLTime RecordInfo 查询时间（dateTime，设备本地时区）。
func gbXMLTime(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02T15:04:05") }

// gbSDPTime 回放 SDP t= 行时间（协议库按 "2006-01-02 15:04:05" 本地时区解析）。
func gbSDPTime(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04:05") }

// parseGBTime 兼容设备返回的时间格式。
func parseGBTime(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05", "2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05Z07:00",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}
