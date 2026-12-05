package backend

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

type OBSSettings struct {
	Enabled             bool   `json:"enabled"`
	URL                 string `json:"url"`
	Password            string `json:"password"`
	BrowserSourceName   string `json:"browserSourceName"`
	SyncSourceOnConnect bool   `json:"syncBrowserSourceOnConnect"`
	RestoreConnection   bool   `json:"shouldRestoreConnection"`
	StopAfterLive       bool   `json:"stopStreamingAfterClose"`
	AutoStartLive       bool   `json:"autoStartLive"`
}

type obsStatus struct {
	Revision          uint64             `json:"revision"`
	Enabled           bool               `json:"enabled"`
	Connected         bool               `json:"connected"`
	Streaming         bool               `json:"streaming"`
	LastStreamStopped bool               `json:"lastStreamStopped"`
	LastError         string             `json:"lastError"`
	OutputID          uint64             `json:"outputId"`
	AutoStart         obsAutoStartStatus `json:"autoStart"`
}

type obsController struct {
	loadSettings   func() (OBSSettings, error)
	saveConnection func(enabled, restore bool) error
	overlayURL     func() (string, error)
	ctx            context.Context
	cancel         context.CancelFunc
	operation      chan struct{}

	mu             sync.Mutex
	state          obsStatus
	client         *obsClient
	outputSequence uint64
	outputEvents   uint64
	endpoint       string
	password       string
	awaitingOutput time.Time
	autoStart      *obsStartJob
}

func newOBSController(opts Options) *obsController {
	if opts.LoadOBSSettings == nil || opts.SaveOBSConnection == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &obsController{
		loadSettings: opts.LoadOBSSettings, saveConnection: opts.SaveOBSConnection, overlayURL: opts.OverlayURL,
		ctx: ctx, cancel: cancel, operation: make(chan struct{}, 1),
	}
}

func (o *obsController) status() obsStatus {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state
}

func (o *obsController) update(change func(*obsStatus)) {
	before := o.state
	change(&o.state)
	if o.state != before {
		o.state.Revision++
	}
}

func (o *obsController) setError(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.update(func(state *obsStatus) {
		state.LastError = ""
		if err != nil {
			state.LastError = err.Error()
		}
	})
}

func (o *obsController) setStreaming(active bool) {
	o.update(func(state *obsStatus) {
		if active && !state.Streaming {
			o.awaitingOutput = time.Time{}
			o.outputSequence++
			state.OutputID = o.outputSequence
			state.LastStreamStopped = false
		} else if !active && state.Streaming {
			state.OutputID = 0
			state.LastStreamStopped = true
		}
		state.Streaming = active
	})
	if job := o.autoStart; job != nil && o.state.AutoStart.Phase == "waiting" &&
		(o.outputSequence > job.outputID || (o.outputSequence == job.outputID && !active)) {
		o.cancelAutoStartLocked("OBS 输出已停止或变更")
	}
}

func (o *obsController) drop(c *obsClient, cause string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.client != c || c == nil {
		return
	}
	o.client = nil
	o.endpoint, o.password = "", ""
	o.awaitingOutput = time.Time{}
	o.cancelAutoStartLocked("OBS 连接已断开")
	o.update(func(state *obsStatus) {
		state.Connected = false
		state.Streaming = false
		state.OutputID = 0
		state.LastStreamStopped = false
		if cause != "" {
			state.LastError = cause
		}
	})
	c.close()
}

func (o *obsController) current() *obsClient {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.client
}

func (o *obsController) close() {
	o.cancel()
	o.cancelAutoStart("助手已退出")
	o.drop(o.current(), "")
}

func (o *obsController) run(ctx context.Context, task func(context.Context, OBSSettings) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(o.ctx, cancel)
	defer stop()
	select {
	case o.operation <- struct{}{}:
		defer func() { <-o.operation }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	settings, err := o.loadSettings()
	if err == nil {
		o.mu.Lock()
		o.update(func(state *obsStatus) { state.Enabled = settings.Enabled })
		o.mu.Unlock()
		o.setError(nil)
		err = task(ctx, settings)
	}
	if err != nil {
		o.setError(err)
	}
	return err
}

func (o *obsController) connect(ctx context.Context, settings OBSSettings) error {
	endpoint, err := obsEndpoint(settings.URL)
	if err != nil {
		return err
	}
	o.mu.Lock()
	current, same := o.client, o.endpoint == endpoint && o.password == settings.Password
	o.mu.Unlock()
	if current != nil && same {
		return o.refresh(ctx, current)
	}
	o.drop(current, "")
	c, err := dialOBS(ctx, endpoint, settings.Password)
	if err != nil {
		return err
	}
	o.mu.Lock()
	if o.ctx.Err() != nil || ctx.Err() != nil {
		o.mu.Unlock()
		c.close()
		return context.Canceled
	}
	o.client, o.endpoint, o.password = c, endpoint, settings.Password
	o.update(func(state *obsStatus) { state.Connected = true })
	o.mu.Unlock()
	go c.receive(func(active bool) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.client == c {
			o.outputEvents++
			o.setStreaming(active)
		}
	}, func() { o.drop(c, "OBS WebSocket 连接已关闭") })
	if err := o.refresh(ctx, c); err != nil {
		o.drop(c, "")
		return err
	}
	if !settings.Enabled || !settings.RestoreConnection {
		if err := o.saveConnection(true, true); err != nil {
			o.drop(c, "")
			return err
		}
	}
	o.mu.Lock()
	o.update(func(state *obsStatus) { state.Enabled = true })
	o.mu.Unlock()
	if settings.SyncSourceOnConnect && strings.TrimSpace(settings.BrowserSourceName) != "" {
		o.setError(o.syncSource(ctx, c, settings.BrowserSourceName))
	}
	return nil
}

func (o *obsController) disconnect(settings OBSSettings) error {
	if err := o.saveConnection(settings.Enabled, false); err != nil {
		return err
	}
	o.drop(o.current(), "")
	return nil
}

func (o *obsController) refresh(ctx context.Context, c *obsClient) error {
	o.mu.Lock()
	before := o.outputEvents
	o.mu.Unlock()
	var reply struct {
		Active *bool `json:"outputActive"`
	}
	if err := c.request(ctx, "GetStreamStatus", nil, &reply); err != nil {
		return err
	}
	if reply.Active == nil {
		return errors.New("OBS 未返回推流状态")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.client != c {
		return errors.New("OBS WebSocket 连接已关闭")
	}
	if o.outputEvents == before {
		o.setStreaming(*reply.Active)
	}
	return nil
}

func (o *obsController) syncSource(ctx context.Context, c *obsClient, name string) error {
	if c == nil {
		return errors.New("请先连接 OBS")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("请先填写 OBS 浏览器源名称")
	}
	if o.overlayURL == nil {
		return errors.New("弹幕源服务未启动")
	}
	url, err := o.overlayURL()
	if err != nil {
		return err
	}
	if err := c.request(ctx, "SetInputSettings", map[string]any{
		"inputName": name, "inputSettings": map[string]string{"url": url}, "overlay": true,
	}, nil); err != nil {
		return err
	}
	return c.request(ctx, "PressInputPropertiesButton", map[string]string{"inputName": name, "propertyName": "refreshnocache"}, nil)
}

func (o *obsController) setStream(ctx context.Context, c *obsClient, server, key string) error {
	if c == nil {
		return errors.New("请先连接 OBS")
	}
	if server == "" || key == "" {
		return errors.New("缺少推流地址或串流密钥")
	}
	return c.request(ctx, "SetStreamServiceSettings", map[string]any{
		"streamServiceType":     "rtmp_common",
		"streamServiceSettings": map[string]any{"service": "Custom", "server": server, "key": key, "use_auth": false},
	}, nil)
}

func (o *obsController) stopStream(ctx context.Context, expectedOutput uint64) error {
	if expectedOutput == 0 {
		o.cancelAutoStart("已主动停止 OBS 推流")
	}
	c := o.current()
	if c == nil {
		if expectedOutput != 0 {
			return nil
		}
		return errors.New("请先连接 OBS")
	}
	if err := o.refresh(ctx, c); err != nil {
		return err
	}
	state := o.status()
	if !state.Streaming || (expectedOutput != 0 && state.OutputID != expectedOutput) {
		return nil
	}
	if err := c.request(ctx, "StopStream", nil, nil); err != nil {
		return err
	}
	return o.refresh(ctx, c)
}
