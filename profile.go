package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const defaultProfileName = "default"

var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

type profile struct {
	name string
	dir  string
}

func openProfile(name string) (profile, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !profileNamePattern.MatchString(name) {
		return profile{}, fmt.Errorf("配置名称必须以字母或数字开头，且只能使用 1 至 40 个字母、数字、下划线或连字符")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return profile{}, fmt.Errorf("无法定位系统配置目录: %w", err)
	}
	dir := filepath.Join(base, "ACFun Live Helper", "profiles", "profile-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return profile{}, fmt.Errorf("无法创建配置目录: %w", err)
	}
	return profile{name: name, dir: dir}, nil
}

func (p profile) lock() (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(p.dir, "instance.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("无法打开配置锁: %w", err)
	}
	locked, err := tryLockProfileFile(file)
	if err != nil || !locked {
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("无法锁定配置 %q: %w", p.name, err)
		}
		return nil, fmt.Errorf("配置 %q 已在使用，请先退出当前实例", p.name)
	}
	return file, nil
}
