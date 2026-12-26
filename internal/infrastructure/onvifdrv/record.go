package onvifdrv

import (
	"context"
	"errors"
	"strings"
	"time"

	onviflib "zweb-server/3rdpart/onvif-go"
	"zweb-server/internal/domain/port"
)

// ONVIF Profile G：设备侧录像检索（Recording Search）与回放取 URI（Replay）。
//
// 一次检索是一个“会话”：FindRecordings 拿 SearchToken → 循环
// GetRecordingSearchResults 累积结果直到 SearchState=Completed → EndSearch。
// 设备只给出每条录像（RecordingToken）的可用时间范围，不返回离散文件片段。

const (
	recordSearchTimeout = 6 * time.Second  // 一次检索总时限
	recordSearchWait    = 500 * time.Millisecond // 单次结果拉取最长阻塞：别让设备把整段 WaitTime 睡满
	recordSearchKeep    = 10 * time.Second // 检索会话保活时长
	recordSearchMax     = 200              // 单次检索最多条目
	recordSearchRounds  = 16               // 结果轮询上限（防设备不阻塞时空转）
)

// SearchRecordings 检索设备侧录像；sourceToken 为空检索全部。
func (c *client) SearchRecordings(ctx context.Context, sourceToken string, fromMs, toMs int64) ([]port.DeviceRecording, error) {
	if !c.c.SupportsRecordingSearch() {
		return nil, port.ErrPlaybackUnsupported
	}
	sourceToken = strings.TrimSpace(sourceToken)
	if sourceToken != "" {
		// 正常情况下 IncludedSources 能直接过滤到本通道；部分设备 SourceId 与
		// 视频源 token 不一致，查不到时退回全量检索再按源匹配。
		if recs, err := c.search(ctx, []string{sourceToken}); err != nil {
			return nil, err
		} else if len(recs) > 0 {
			return recs, nil
		}
	}
	recs, err := c.search(ctx, nil)
	if err != nil {
		return nil, err
	}
	if sourceToken == "" {
		return recs, nil
	}
	matched := make([]port.DeviceRecording, 0, len(recs))
	for _, r := range recs {
		if strings.EqualFold(r.SourceID, sourceToken) {
			matched = append(matched, r)
		}
	}
	if len(matched) > 0 {
		return matched, nil
	}
	// 单通道设备录像条目未带源标识：直接采用。
	if len(recs) == 1 {
		return recs, nil
	}
	return nil, nil
}

// search 执行一次完整检索会话并归一化结果。
func (c *client) search(ctx context.Context, sources []string) ([]port.DeviceRecording, error) {
	sctx, cancel := context.WithTimeout(ctx, recordSearchTimeout)
	defer cancel()

	token, err := c.c.FindRecordings(sctx, onviflib.SearchScope{IncludedSources: sources}, recordSearchMax, recordSearchKeep)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("设备未返回检索标识")
	}
	defer func() {
		ectx, ecancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer ecancel()
		_ = c.c.EndSearch(ectx, token)
	}()

	var infos []onviflib.RecordingInformation
	for round := 0; round < recordSearchRounds; round++ {
		res, err := c.c.GetRecordingSearchResults(sctx, token, 1, recordSearchMax, recordSearchWait)
		if err != nil {
			if len(infos) > 0 {
				break // 已拿到部分结果：不再报错，交给上层用
			}
			return nil, err
		}
		infos = append(infos, res.Recordings...)
		if strings.EqualFold(res.SearchState, "Completed") {
			break
		}
		if sctx.Err() != nil {
			break // 超时：返回已拿到的结果
		}
		if len(res.Recordings) == 0 {
			// 设备未按 WaitTime 阻塞时避免空转猛打设备。
			select {
			case <-sctx.Done():
				return normalizeRecordings(infos), nil
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return normalizeRecordings(infos), nil
}

// ReplayURI 取录像回放 RTSP 地址。
func (c *client) ReplayURI(ctx context.Context, recordingToken string) (string, error) {
	if !c.c.SupportsReplay() {
		return "", port.ErrPlaybackUnsupported
	}
	return c.c.GetReplayUri(ctx, recordingToken)
}

// normalizeRecordings 设备录像信息 → 归一化条目：取视频轨时间范围，按 token 去重。
func normalizeRecordings(infos []onviflib.RecordingInformation) []port.DeviceRecording {
	out := make([]port.DeviceRecording, 0, len(infos))
	seen := make(map[string]bool, len(infos))
	for _, info := range infos {
		token := strings.TrimSpace(info.RecordingToken)
		if token == "" || seen[token] {
			continue
		}
		start, end := recordingRange(info)
		if end <= start {
			continue
		}
		// SourceId 是建录像方自定义的 URI，不一定等于视频源 token；优先用
		// RecordingSourceInformation.VideoSourceToken 匹配通道（= channel.ExternalKey）。
		sourceID := strings.TrimSpace(info.Source.VideoSourceToken)
		if sourceID == "" {
			sourceID = strings.TrimSpace(info.Source.SourceID)
		}
		seen[token] = true
		out = append(out, port.DeviceRecording{
			Token: token, SourceID: sourceID, StartMs: start, EndMs: end,
		})
	}
	return out
}

// recordingRange 取录像可用时间范围：优先视频轨，其次最早/最晚录像时间。
func recordingRange(info onviflib.RecordingInformation) (int64, int64) {
	var from, to string
	for _, t := range info.Tracks {
		if strings.EqualFold(strings.TrimSpace(t.TrackType), "Video") {
			from, to = t.DataFrom, t.DataTo
			break
		}
	}
	if from == "" || to == "" {
		from, to = info.EarliestRecording, info.LatestRecording
	}
	start, ok1 := parseONVIFTime(from)
	end, ok2 := parseONVIFTime(to)
	if !ok1 || !ok2 {
		return 0, 0
	}
	return start, end
}

// parseONVIFTime 解析 ONVIF 时间（UTC，RFC3339 族；个别设备省略时区按本地处理）。
func parseONVIFTime(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	// 带时区的按标准解析；不带时区的（设备不规范）按本地时区理解。
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z", "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), true
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}
