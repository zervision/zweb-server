package playback

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"zweb-server/internal/domain/channel"
	"zweb-server/internal/domain/device"
	"zweb-server/internal/domain/port"
)

// pluginPlaybackReadyTimeout 插件回放起流后等待媒体节点出流的上限。
const pluginPlaybackReadyTimeout = 10 * time.Second

// pluginDriver SDK 插件设备侧录像查询/回放驱动。
// 流程：插件 record/query 检索 → OpenRTP 收流口 → 插件 playback/start
// （优先推 RTP/PS 到 ZMS；插件回退 rtsp_url 时由 ZMS 拉流代理）→ 等待出流。
// 与预览共用同一套媒体面：流名 <设备内码>_<通道内码>_playback。
type pluginDriver struct{ s *Service }

func (d pluginDriver) Protocol() string { return device.ProtocolPlugin }

// pluginIDs 取插件回放所需标识：绑定记录的插件实例、设备 UID、通道外部键。
func pluginIDs(dev *device.Device, ch *channel.Channel, b *device.Binding) (instID, deviceUID, channelKey string, err error) {
	if dev == nil || ch == nil || b == nil {
		return "", "", "", errors.New("设备或通道不存在")
	}
	deviceUID = strings.TrimSpace(b.ExternalID)
	channelKey = strings.TrimSpace(ch.ExternalKey)
	if deviceUID == "" || channelKey == "" {
		return "", "", "", errors.New("设备或通道缺少插件标识，请先同步设备")
	}
	return strings.TrimSpace(b.PluginInstanceID), deviceUID, channelKey, nil
}

// pluginStream 插件只区分主/子码流，空值按主码流处理。
func pluginStream(stream string) string {
	if strings.EqualFold(strings.TrimSpace(stream), "sub") {
		return "sub"
	}
	return "main"
}

// QueryRecords 经插件检索设备侧录像。
func (d pluginDriver) QueryRecords(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, q port.RecordQuery) ([]port.RecordedSegment, error) {
	if d.s.plugin == nil {
		return nil, port.ErrPlaybackUnsupported
	}
	if q.EndMs <= q.StartMs {
		return nil, errors.New("查询时间段无效")
	}
	instID, deviceUID, channelKey, err := pluginIDs(dev, ch, b)
	if err != nil {
		return nil, err
	}
	segs, err := d.s.plugin.QueryRecords(ctx, instID, dev.ID, deviceUID, channelKey, pluginStream(q.Stream), q.StartMs, q.EndMs)
	if err != nil {
		return nil, err
	}
	return normalizePluginRecords(segs), nil
}

// StartPlayback 起播设备侧回放。
func (d pluginDriver) StartPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding, req port.PlaybackRequest) (*port.PlaybackStream, error) {
	if d.s.plugin == nil {
		return nil, port.ErrPlaybackUnsupported
	}
	if req.StartMs <= 0 || req.EndMs <= req.StartMs {
		return nil, errors.New("回放时间段无效")
	}
	if d.s.zms == nil {
		return nil, errors.New("媒体客户端未配置")
	}
	instID, deviceUID, channelKey, err := pluginIDs(dev, ch, b)
	if err != nil {
		return nil, err
	}
	node, err := d.s.pickNode()
	if err != nil {
		return nil, err
	}
	stream := playbackStream(dev, ch)
	if stream == "" {
		return nil, errors.New("设备或通道内码缺失")
	}

	// 同一通道只保留一路回放：先回收旧会话与残留收流口/代理。
	d.s.mu.Lock()
	stale := d.s.sessions[stream]
	delete(d.s.sessions, stream)
	d.s.mu.Unlock()
	if stale != nil {
		d.s.closeSession(context.Background(), stale)
	} else {
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
	}

	rtpPort, err := d.s.zms.OpenRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream, 0)
	if err != nil {
		return nil, fmt.Errorf("开启回放收流口失败: %w", err)
	}
	sdpIP := strings.TrimSpace(node.HookIP)
	if sdpIP == "" {
		sdpIP = node.IP
	}
	src, err := d.s.plugin.Start(ctx, instID, dev.ID, deviceUID, channelKey,
		pluginStream(req.Stream), req.StartMs, req.EndMs,
		&PluginPush{SDPIP: sdpIP, RTPPort: rtpPort, Mode: "UDP"})
	if err != nil {
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		return nil, fmt.Errorf("插件开始回放失败: %w", err)
	}

	var proxyKey string
	transport := ""
	if src != nil {
		transport = strings.TrimSpace(src.Transport)
		if transport == "" && strings.TrimSpace(src.RTSPURL) != "" {
			transport = "rtsp_url"
		}
	}
	if transport == "rtsp_url" {
		rtsp := strings.TrimSpace(src.RTSPURL)
		if rtsp == "" {
			_ = d.s.plugin.Stop(ctx, instID, dev.ID, deviceUID, channelKey, stream)
			_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
			return nil, errors.New("插件未返回可用的回放流源")
		}
		key, perr := d.s.zms.AddStreamProxy(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream, rtsp)
		if perr != nil {
			_ = d.s.plugin.Stop(ctx, instID, dev.ID, deviceUID, channelKey, stream)
			_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
			return nil, fmt.Errorf("插件回放拉流代理失败: %w", perr)
		}
		proxyKey = key
	}

	if err := d.s.waitStream(ctx, *node, stream, pluginPlaybackReadyTimeout); err != nil {
		// 起流失败：回收插件侧回放、代理与收流口，避免留下僵尸流。
		_ = d.s.plugin.Stop(context.Background(), instID, dev.ID, deviceUID, channelKey, stream)
		if proxyKey != "" {
			_ = d.s.zms.DelStreamProxy(ctx, node.IP, node.HTTPPort, node.Secret, proxyKey)
		}
		_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		return nil, err
	}
	if proxyKey != "" {
		d.s.setProxyKey(stream, proxyKey)
	}

	sess := &session{
		deviceID: dev.ID, channelID: ch.ID, protocol: device.ProtocolPlugin,
		stream: stream, proxyKey: proxyKey, node: *node,
		pluginInstID: instID, pluginExtID: deviceUID, pluginChKey: channelKey,
	}
	d.s.mu.Lock()
	d.s.sessions[stream] = sess
	d.s.mu.Unlock()
	return &port.PlaybackStream{URLs: playURLs(*node, liveApp, stream), SessionID: stream}, nil
}

// StopPlayback 停止设备侧回放（幂等）。
func (d pluginDriver) StopPlayback(ctx context.Context, ch *channel.Channel, dev *device.Device, b *device.Binding) error {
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
	// 无会话记录（进程重启等）：尽力回收插件句柄与同名流。
	if d.s.plugin != nil {
		if instID, deviceUID, channelKey, err := pluginIDs(dev, ch, b); err == nil {
			_ = d.s.plugin.Stop(ctx, instID, dev.ID, deviceUID, channelKey, stream)
		}
	}
	if d.s.zms != nil {
		if node, err := d.s.pickNode(); err == nil {
			if pk := d.s.takeProxyKey(stream); pk != "" {
				_ = d.s.zms.DelStreamProxy(ctx, node.IP, node.HTTPPort, node.Secret, pk)
			}
			_ = d.s.zms.CloseRTP(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
			_ = d.s.zms.CloseStream(ctx, node.IP, node.HTTPPort, node.Secret, liveApp, stream)
		}
	}
	return nil
}

// normalizePluginRecords 过滤非法片段并按开始时间升序。
func normalizePluginRecords(segs []port.RecordedSegment) []port.RecordedSegment {
	out := make([]port.RecordedSegment, 0, len(segs))
	for _, s := range segs {
		if s.EndMs <= s.StartMs {
			continue
		}
		if s.DurationMs <= 0 {
			s.DurationMs = s.EndMs - s.StartMs
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartMs < out[j].StartMs })
	return out
}
