package backend

import (
	"errors"
	"strings"

	"github.com/orzogc/acfundanmu"
	"github.com/valyala/fastjson"
)

type liveStarter interface {
	StartLive(title, coverFile, streamName string, portrait, panoramic bool, liveType *acfundanmu.LiveType) (string, error)
}

type liveStartOptions struct {
	title, coverFile    string
	portrait, panoramic bool
	liveType            acfundanmu.LiveType
}

func readLiveStartOptions(v *fastjson.Value) liveStartOptions {
	return liveStartOptions{
		title:     string(v.GetStringBytes("data", "title")),
		coverFile: string(v.GetStringBytes("data", "coverFile")),
		portrait:  v.GetBool("data", "portrait"),
		panoramic: v.GetBool("data", "panoramic"),
		liveType: acfundanmu.LiveType{
			CategoryID:    v.GetInt("data", "categoryID"),
			SubCategoryID: v.GetInt("data", "subCategoryID"),
		},
	}
}

func (opts liveStartOptions) validate() error {
	if strings.TrimSpace(opts.title) == "" || strings.TrimSpace(opts.coverFile) == "" {
		return errors.New("开播前请填写标题并选择封面")
	}
	return nil
}

func (opts liveStartOptions) start(upstream liveStarter, streamName string) (string, error) {
	liveID, err := upstream.StartLive(opts.title, opts.coverFile, streamName, opts.portrait, opts.panoramic, &opts.liveType)
	if err == nil && liveID == "" {
		err = errors.New("AcFun 未返回直播场次")
	}
	return liveID, err
}
