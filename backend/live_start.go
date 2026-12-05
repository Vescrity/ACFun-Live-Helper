package backend

import (
	"context"
	"errors"
	"strings"

	"github.com/orzogc/acfundanmu"
	"github.com/valyala/fastjson"
)

type liveStarter interface {
	StartLive(title, coverFile, streamName string, portrait, panoramic bool, liveType *acfundanmu.LiveType) (string, error)
}

type CoverSelection struct {
	Ref  string
	Crop *CoverCrop
}

type CoverCrop struct {
	X, Y, Zoom float64
	Aspect     string
}

func readCoverSelection(req *fastjson.Value) CoverSelection {
	selection := CoverSelection{Ref: strings.TrimSpace(string(req.GetStringBytes("data", "coverFile")))}
	if crop := req.Get("data", "coverCrop"); crop != nil && crop.Type() == fastjson.TypeObject {
		number := func(key string, fallback float64) float64 {
			value := crop.Get(key)
			if value != nil && value.Type() == fastjson.TypeNumber {
				return value.GetFloat64()
			}
			return fallback
		}
		selection.Crop = &CoverCrop{
			X: number("x", 50), Y: number("y", 50), Zoom: number("zoom", 1),
			Aspect: string(crop.GetStringBytes("aspect")),
		}
	}
	return selection
}

func (s *Server) prepareLiveCover(ctx context.Context, selection CoverSelection) (string, func(), error) {
	if selection.Ref == "" {
		return "", func() {}, nil
	}
	if s.resolveCover == nil {
		return "", nil, errors.New("封面服务未启用")
	}
	return s.resolveCover(ctx, selection)
}

type liveStartOptions struct {
	title               string
	cover               CoverSelection
	portrait, panoramic bool
	liveType            acfundanmu.LiveType
}

func readLiveStartOptions(v *fastjson.Value) liveStartOptions {
	return liveStartOptions{
		title:     string(v.GetStringBytes("data", "title")),
		cover:     readCoverSelection(v),
		portrait:  v.GetBool("data", "portrait"),
		panoramic: v.GetBool("data", "panoramic"),
		liveType: acfundanmu.LiveType{
			CategoryID:    v.GetInt("data", "categoryID"),
			SubCategoryID: v.GetInt("data", "subCategoryID"),
		},
	}
}

func (opts liveStartOptions) validate() error {
	if strings.TrimSpace(opts.title) == "" || opts.cover.Ref == "" {
		return errors.New("开播前请填写标题并选择封面")
	}
	return nil
}

func (opts liveStartOptions) start(upstream liveStarter, streamName, preparedCover string) (string, error) {
	liveID, err := upstream.StartLive(opts.title, preparedCover, streamName, opts.portrait, opts.panoramic, &opts.liveType)
	if err == nil && liveID == "" {
		err = errors.New("AcFun 未返回直播场次")
	}
	return liveID, err
}
