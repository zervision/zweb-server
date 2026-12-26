// Package onvifdrv 用 3rdpart/onvif-go 实现 application/onvif 的 Client/Factory 接口。
package onvifdrv

import (
	"context"
	"fmt"
	"sync"
	"time"

	onviflib "zweb-server/3rdpart/onvif-go"
	onvifapp "zweb-server/internal/application/onvif"
)

const (
	requestTimeout = 8 * time.Second
	// sessionTTL ONVIF 会话复用时长：Initialize（GetCapabilities）等发现步骤
	// 每路操作都重来一遍太亏，同一设备短时间内的操作复用同一个客户端。
	sessionTTL = 3 * time.Minute
)

type sessionEntry struct {
	client  onvifapp.Client
	expires time.Time
}

// Factory 按接入地址创建 ONVIF 会话（短时缓存，避免每次操作重新 Initialize）。
type Factory struct {
	mu       sync.Mutex
	sessions map[string]*sessionEntry
}

func NewFactory() *Factory { return &Factory{sessions: make(map[string]*sessionEntry)} }

// Open 创建客户端并发现各服务端点（Initialize）；鉴权失败/不可达在此返回错误。
func (f *Factory) Open(ctx context.Context, endpoint, username, password string) (onvifapp.Client, error) {
	key := endpoint + "\x00" + username + "\x00" + password
	now := time.Now()
	f.mu.Lock()
	if e := f.sessions[key]; e != nil && now.Before(e.expires) {
		e.expires = now.Add(sessionTTL)
		c := e.client
		f.mu.Unlock()
		return c, nil
	}
	delete(f.sessions, key)
	f.mu.Unlock()

	c, err := onviflib.NewClient(endpoint,
		onviflib.WithCredentials(username, password),
		onviflib.WithTimeout(requestTimeout),
	)
	if err != nil {
		return nil, err
	}
	if err := c.Initialize(ctx); err != nil {
		return nil, err
	}
	cl := &client{c: c}
	f.mu.Lock()
	for k, e := range f.sessions {
		if now.After(e.expires) {
			delete(f.sessions, k)
		}
	}
	f.sessions[key] = &sessionEntry{client: cl, expires: now.Add(sessionTTL)}
	f.mu.Unlock()
	return cl, nil
}

type client struct {
	c *onviflib.Client
}

func (c *client) DeviceInformation(ctx context.Context) (*onvifapp.Info, error) {
	info, err := c.c.GetDeviceInformation(ctx)
	if err != nil {
		return nil, err
	}
	return &onvifapp.Info{
		Manufacturer: info.Manufacturer,
		Model:        info.Model,
		Firmware:     info.FirmwareVersion,
		SerialNumber: info.SerialNumber,
	}, nil
}

func (c *client) Profiles(ctx context.Context) ([]*onvifapp.Profile, error) {
	ps, err := c.c.GetProfiles(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*onvifapp.Profile, 0, len(ps))
	for _, p := range ps {
		item := &onvifapp.Profile{Token: p.Token, Name: p.Name, HasPTZ: p.PTZConfiguration != nil}
		if p.VideoEncoderConfiguration != nil {
			item.Codec = p.VideoEncoderConfiguration.Encoding
			if r := p.VideoEncoderConfiguration.Resolution; r != nil && r.Width > 0 {
				item.Resolution = fmt.Sprintf("%dx%d", r.Width, r.Height)
			}
		}
		if p.VideoSourceConfiguration != nil {
			item.VideoSourceToken = p.VideoSourceConfiguration.SourceToken
		}
		out = append(out, item)
	}
	return out, nil
}

func (c *client) StreamURI(ctx context.Context, profileToken string) (string, error) {
	uri, err := c.c.GetStreamURI(ctx, profileToken)
	if err != nil {
		return "", err
	}
	if uri == nil || uri.URI == "" {
		return "", fmt.Errorf("设备未返回取流地址")
	}
	return uri.URI, nil
}

// ===== PTZ / 预置位（客户端播放器用） =====

func (c *client) MovePTZ(ctx context.Context, profileToken string, panX, panY, zoom float64) error {
	speed := &onviflib.PTZSpeed{}
	if panX != 0 || panY != 0 {
		speed.PanTilt = &onviflib.Vector2D{X: panX, Y: panY}
	}
	if zoom != 0 {
		speed.Zoom = &onviflib.Vector1D{X: zoom}
	}
	return c.c.ContinuousMove(ctx, profileToken, speed, nil)
}

func (c *client) StopPTZ(ctx context.Context, profileToken string) error {
	return c.c.Stop(ctx, profileToken, true, true)
}

func (c *client) GetPresets(ctx context.Context, profileToken string) ([]*onvifapp.Preset, error) {
	list, err := c.c.GetPresets(ctx, profileToken)
	if err != nil {
		return nil, err
	}
	out := make([]*onvifapp.Preset, 0, len(list))
	for _, p := range list {
		if p == nil {
			continue
		}
		out = append(out, &onvifapp.Preset{ID: p.Token, Name: p.Name})
	}
	return out, nil
}

func (c *client) SetPreset(ctx context.Context, profileToken, name, presetToken string) (string, error) {
	return c.c.SetPreset(ctx, profileToken, name, presetToken)
}

func (c *client) GotoPreset(ctx context.Context, profileToken, presetToken string) error {
	return c.c.GotoPreset(ctx, profileToken, presetToken, nil)
}

func (c *client) RemovePreset(ctx context.Context, profileToken, presetToken string) error {
	return c.c.RemovePreset(ctx, profileToken, presetToken)
}

func (c *client) CreatePullPoint(ctx context.Context, termination time.Duration) (string, time.Time, error) {
	sub, err := c.c.CreatePullPointSubscription(ctx, "", &termination, "")
	if err != nil {
		return "", time.Time{}, err
	}
	return sub.SubscriptionReference, sub.TerminationTime, nil
}

func (c *client) PullMessages(ctx context.Context, ref string, timeout time.Duration, limit int) ([]onvifapp.Notification, error) {
	msgs, err := c.c.PullMessages(ctx, ref, timeout, limit)
	if err != nil {
		return nil, err
	}
	out := make([]onvifapp.Notification, 0, len(msgs))
	for i := range msgs {
		m := &msgs[i]
		n := onvifapp.Notification{
			Topic:  m.Topic,
			Time:   m.Message.UtcTime,
			Source: simpleItemMap(m.Message.Source),
			Data:   simpleItemMap(m.Message.Data),
		}
		// 事件源 token：按常见字段名依次取。
		for _, key := range []string{"Source", "VideoSourceConfigurationToken", "Token"} {
			if v := n.Source[key]; v != "" {
				n.SourceToken = v
				break
			}
		}
		out = append(out, n)
	}
	return out, nil
}

func (c *client) RenewSubscription(ctx context.Context, ref string, termination time.Duration) (time.Time, error) {
	_, expire, err := c.c.RenewSubscription(ctx, ref, termination)
	return expire, err
}

func (c *client) Unsubscribe(ctx context.Context, ref string) error {
	return c.c.Unsubscribe(ctx, ref)
}

func simpleItemMap(items []onviflib.SimpleItem) map[string]string {
	if len(items) == 0 {
		return nil
	}
	out := make(map[string]string, len(items))
	for _, it := range items {
		out[it.Name] = it.Value
	}
	return out
}
