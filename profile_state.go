package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type profileState map[string]json.RawMessage

type profileStatePatch struct {
	Set    profileState `json:"set"`
	Remove []string     `json:"remove"`
}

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
	delete(state, `["account"]`)
	return state, nil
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
	data, err := json.Marshal(state)
	return string(data), err
}

func (a *App) PatchSharedState(payload string) error {
	if a.isMini {
		return errors.New("悬浮窗不能保存共享配置")
	}
	var patch profileStatePatch
	if err := json.Unmarshal([]byte(payload), &patch); err != nil {
		return err
	}
	for key := range patch.Set {
		var path []string
		if err := json.Unmarshal([]byte(key), &path); err != nil || len(path) < 1 || len(path) > 3 {
			return errors.New("配置字段格式错误")
		}
		if path[0] == "account" {
			return errors.New("账号会话由后端保存")
		}
		for _, part := range path {
			if part == "" || part == "__proto__" || part == "constructor" || part == "prototype" {
				return errors.New("无效的配置字段")
			}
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
	return replaceProfileFile(filepath.Join(a.profile.dir, "profile-state.json"), data)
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
