package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"aclivehelper/backend"
)

type profileState map[string]json.RawMessage

type profileStatePatch struct {
	Set    profileState `json:"set"`
	Remove []string     `json:"remove"`
}

var errInvalidProfilePatch = errors.New("配置更新内容无效")

func (a *App) readProfileState() (profileState, error) {
	data, err := os.ReadFile(filepath.Join(a.profile.dir, "profile-state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return make(profileState), nil
	}
	if err != nil {
		return nil, err
	}
	var state profileState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("读取配置: %w", err)
	}
	if state == nil {
		return nil, errors.New("配置文件应为 JSON 对象")
	}
	for key := range state {
		var path []string
		if json.Unmarshal([]byte(key), &path) == nil && len(path) != 0 && backendOnlyStateField(path[0]) {
			delete(state, key)
		}
	}
	return state, nil
}

func backendOnlyStateField(root string) bool {
	switch root {
	case "account", "liveHistory", "liveHistoryByUser", "liveDailyStatsByUser", "liveTimerByUser", "liveSummaryByUser":
		return true
	default:
		return false
	}
}

func validateSharedSetting(key string, value json.RawMessage) error {
	var path []string
	if err := json.Unmarshal([]byte(key), &path); err != nil || len(path) < 1 || len(path) > 2 {
		return errors.New("配置字段格式错误")
	}
	if backendOnlyStateField(path[0]) {
		return errors.New("账号会话和直播记录由后端保存")
	}
	for _, part := range path {
		if part == "" || part == "__proto__" || part == "constructor" || part == "prototype" {
			return errors.New("无效的配置字段")
		}
	}
	if path[0] == "overlay" {
		if len(path) != 2 || key != overlayKey(path[1]) {
			return errors.New("弹幕源样式字段格式错误")
		}
		rule, exists := overlayFields[path[1]]
		if !exists || (value != nil && !rule.accepts(value)) {
			return fmt.Errorf("无效的弹幕源样式：%s", path[1])
		}
	}
	return nil
}

func (a *App) GetSharedState() (string, error) {
	if a.isMini {
		return "", errors.New("悬浮窗不能读取共享配置")
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	state, err := a.readProfileState()
	if err != nil {
		return "", err
	}
	var password string
	if raw, ok := state[obsKey("password")]; ok {
		_ = json.Unmarshal(raw, &password)
		delete(state, obsKey("password"))
	}
	state[obsKey("hasPassword")] = json.RawMessage(strconv.FormatBool(password != ""))
	data, err := json.Marshal(state)
	return string(data), err
}

func (a *App) PatchSharedState(payload string) error {
	if a.isMini {
		return errors.New("悬浮窗不能保存共享配置")
	}
	var patch *profileStatePatch
	if err := json.Unmarshal([]byte(payload), &patch); err != nil {
		return fmt.Errorf("%w: %v", errInvalidProfilePatch, err)
	}
	if patch == nil {
		return errInvalidProfilePatch
	}
	for key, value := range patch.Set {
		if err := validateSharedSetting(key, value); err != nil {
			return fmt.Errorf("%w: %v", errInvalidProfilePatch, err)
		}
	}
	for _, key := range patch.Remove {
		if err := validateSharedSetting(key, nil); err != nil {
			return fmt.Errorf("%w: %v", errInvalidProfilePatch, err)
		}
	}
	if len(patch.Set) == 0 && len(patch.Remove) == 0 {
		return nil
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	state, err := a.readProfileState()
	if err != nil {
		return err
	}
	for _, key := range patch.Remove {
		delete(state, key)
	}
	for key, value := range patch.Set {
		state[key] = value
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := replaceProfileFile(filepath.Join(a.profile.dir, "profile-state.json"), data); err != nil {
		return err
	}
	a.overlay.setStyle(overlayStyleSnapshot(state))
	return nil
}

func obsKey(field string) string { return `["obs","` + field + `"]` }

func (a *App) loadOBSSettings() (backend.OBSSettings, error) {
	settings := backend.OBSSettings{SyncSourceOnConnect: true, AutoStartLive: true}
	a.stateMu.Lock()
	state, err := a.readProfileState()
	a.stateMu.Unlock()
	if err != nil {
		return settings, err
	}
	values := map[string]json.RawMessage{}
	for _, field := range []string{
		"enabled", "url", "password", "browserSourceName", "syncBrowserSourceOnConnect",
		"shouldRestoreConnection", "stopStreamingAfterClose", "autoStartLive",
	} {
		if value, ok := state[obsKey(field)]; ok {
			values[field] = value
		}
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal(encoded, &settings); err != nil {
		return settings, fmt.Errorf("读取 OBS 配置失败: %w", err)
	}
	return settings, nil
}

func (a *App) saveOBSConnection(enabled, restore bool) error {
	patch, err := json.Marshal(profileStatePatch{Set: profileState{
		obsKey("enabled"):                 json.RawMessage(strconv.FormatBool(enabled)),
		obsKey("shouldRestoreConnection"): json.RawMessage(strconv.FormatBool(restore)),
	}})
	if err != nil {
		return err
	}
	return a.PatchSharedState(string(patch))
}

func replaceProfileFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
