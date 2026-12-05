package backend

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orzogc/acfundanmu"
)

const (
	heartbeatJSON  = `{"type":1}`                                        // 心跳包
	respJSON       = `{"type":%d,"requestID":%s,"result":1,"data":%s}`   // 响应
	respNoDataJSON = `{"type":%d,"requestID":%s,"result":1}`             // 没有 data 的响应
	respErrJSON    = `{"type":%d,"requestID":%s,"result":%d,"error":%s}` // 错误响应
)

// 基础类型
const (
	heartbeatType = iota + 1
	loginType
	_
	_
	_
	_ // 6 was used to upload credentials from the browser.
	QRCodeLoginType
	QRCodeScannedType
	QRCodeLoginCancelType
	QRCodeLoginSuccessType
	getSessionType
	logoutType
	miniStateType
)

// 命令类型
const (
	restartDanmuType = iota + 100
	_
	getWatchingListType
	getBillboardType
	getSummaryType
	getLuckListType
	getPlaybackType
	getAllGiftListType
	getWalletBalanceType
	getUserLiveInfoType
	getAllLiveListType
	uploadImageType
	getLiveDataType
	getScheduleListType
	getGiftListType
	getUserInfoType
	getLiveCutInfoType
	getLiveJournalType
	deleteLiveRecordType
)

// 动态 / 礼物统计类型
const (
	addMomentType = iota + 400
	getRewardRecordsType
)

const (
	obsStatusType = iota + 500
	obsConnectType
	obsDisconnectType
	obsSyncSourceType
	obsPushConfigType
	obsStartType
	obsStopType
)

const (
	getManagerListType = iota + 200
	addManagerType
	deleteManagerType
	getAllKickHistoryType
	managerKickType
	authorKickType
)

const (
	getMedalDetailType = iota + 300
	getMedalListType
	getMedalRankListType
	getUserMedalType
	wearMedalType
	cancelWearMedalType
)

const (
	checkLiveAuthType = iota + 900
	getLiveTypeListType
	getPushConfigType
	getLiveStatusType
	getTranscodeInfoType
	startLiveType
	stopLiveType
	changeTitleAndCoverType
	getLiveCutStatusType
	setLiveCutStatusType
	sendCommentType
)

// 弹幕类型
const (
	commentType = iota + 1000
	likeType
	enterRoomType
	followAuthorType
	throwBananaType
	giftType
	richTextType
	joinClubType
	shareLiveType
)

// 状态信号类型
const (
	danmuStopType = iota + 2000
	bananaCountType
	displayInfoType
	topUsersType
	recentCommentType
	redpackListType
	danmuStopErrType = 2999
)

// 连麦类型
const (
	chatCallType = iota + 2100
	chatAcceptType
	chatReadyType
	chatEndType
)

// 通知信号类型
const (
	kickedOutType = iota + 3000
	violationAlertType
	managerStateType
)

// 富文本类型
const (
	richTextUserInfoType = iota + 1900
	richTextPlainType
	richTextImageType
)

// 错误码
const (
	jsonParseErr   = iota + 10 // 请求的 json 解析错误
	invalidReqType             // 无效的请求 type
	invalidReqData             // 无效的请求 data
	reqHandleErr               // 处理请求时出现错误
	needLogin                  // 需要登陆
)

const timeout = 10 * time.Second
const idleTimeout = 60 * time.Second

func quote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// WebSocket 连接
type wsConn struct {
	c          *websocket.Conn
	writeMu    sync.Mutex
	remoteAddr string
	server     *Server
	isMini     bool
	account    *session
	client     *acLive
}

// 直播相关信息
type acLive struct {
	conn             *wsConn
	ac               *acfundanmu.AcFunLive
	visitorToken     string
	visitorTokenTime time.Time
}
