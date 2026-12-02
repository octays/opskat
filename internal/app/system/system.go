// Package system 实现 system binder：设置、凭证、资产 CRUD、状态、字体、重启等控制面方法。
//
// 同时承载所有 binder 共用的 LangProvider/WindowActivator 接口实现：
// 语言状态作为唯一可信源在 system 里，其它 binder 持有 *system.System 通过 Lang() 读取。
package system

import (
	"context"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/octays/opskat/internal/pkg/macbtn"
	"github.com/octays/opskat/internal/service/update_svc"
	"github.com/octays/opskat/internal/sshpool"
)

// SkillContent 内嵌的 skill/plugin 文件内容（由 main.go 通过 go:embed 注入）
type SkillContent struct {
	SkillMD               string
	CommandsMD            string
	InitMD                string
	PluginJSON            string
	MarketplaceJSON       string
	PluginMarketplaceJSON string
}

// System 控制面 binder：设置、凭证、资产、状态、重启、字体等。
// 同时是 LangProvider / WindowActivator 实现。
type System struct {
	appCtx       context.Context
	ctx          context.Context
	skillContent SkillContent

	mu   sync.RWMutex
	lang string

	// sshPool 由 main.go 经 SetSSHPool 注入；测试连接经 SSH 隧道拨号时交给 tester。
	sshPool *sshpool.Pool

	githubAuthCancel context.CancelFunc
	confirmQuit      func()
	quitShownAckCh   chan struct{}

	// storeRefresh refreshes the extension store index (SetExtensionStoreRefresher).
	storeRefresh func(context.Context) error

	// onLanguageChange 在语言切换后回调（main.go 用它重建原生应用菜单的文案）。
	onLanguageChange func()
	// emit replaces the Wails event emit in tests.
	emit func(event string, data ...any)
}

//wails:ignore
func (s *System) SetConfirmQuitHandler(handler func()) { s.confirmQuit = handler }

// WaitQuitConfirmShown 暴露给 main.go 的 OnBeforeClose：前端接手退出确认框后回执。
// 拿不到回执说明前端已经弹不出对话框，此时必须放行，否则窗口永远关不掉。
//
//wails:ignore
func (s *System) WaitQuitConfirmShown() <-chan struct{} { return s.quitShownAckCh }

// DrainQuitConfirmShown 在 emit app:quit-confirm 之前清掉上一次残留的回执。
func (s *System) DrainQuitConfirmShown() {
	select {
	case <-s.quitShownAckCh:
	default:
	}
}

// subscribeQuitConfirmShown 在 Startup 中注册：前端显示退出确认框后
// EventsEmit("app:quit-confirm-shown")。
func (s *System) subscribeQuitConfirmShown(ctx context.Context) {
	application.Get().Event.On("app:quit-confirm-shown", func(_ *application.CustomEvent) {
		select {
		case s.quitShownAckCh <- struct{}{}:
		default:
		}
	})
}

// ConfirmQuit records that the user accepted interruption of running tasks.
func (s *System) ConfirmQuit() {
	if s.confirmQuit != nil {
		s.confirmQuit()
	}
	if s.ctx != nil {
		application.Get().Quit()
	}
}

type windowRuntimeOps struct {
	IsMinimised    func(context.Context) bool
	Unminimise     func(context.Context)
	Show           func(context.Context)
	SetAlwaysOnTop func(context.Context, bool)
}

var windowOps = windowRuntimeOps{
	IsMinimised: func(_ context.Context) bool {
		w, _ := application.Get().Window.GetByName("main")
		return w.IsMinimised()
	},
	Unminimise: func(_ context.Context) { w, _ := application.Get().Window.GetByName("main"); w.UnMinimise() },
	Show:       func(_ context.Context) { w, _ := application.Get().Window.GetByName("main"); w.Show() },
	SetAlwaysOnTop: func(_ context.Context, value bool) {
		w, _ := application.Get().Window.GetByName("main")
		w.SetAlwaysOnTop(value)
	},
}

// New 构造 System binder。appCtx 来自 main.go 的根 context（cancel 后所有 binder 退出）。
func New(appCtx context.Context, skill SkillContent) *System {
	return &System{
		appCtx:         appCtx,
		skillContent:   skill,
		lang:           "zh-cn",
		quitShownAckCh: make(chan struct{}, 1),
	}
}

// Startup Wails 启动回调：保存 Wails ctx 后续 EventsEmit 用，并触发自动更新检查、emit 系统状态。
func (s *System) Startup(ctx context.Context) {
	s.ctx = ctx
	// 更新检查带上 GitHub Token（配置了备份 Token 就有）：共享出口上匿名 API
	// 配额常被邻居耗尽（403 rate limit），带 Token 升到按用户 5000 次/小时。
	update_svc.SetGitHubTokenProvider(func() string {
		token, err := s.GetGitHubToken()
		if err != nil {
			return ""
		}
		return token
	})
	s.subscribeQuitConfirmShown(ctx)
	s.startAutoUpdateCheck()
	s.emitSystemStatusImpl()
	s.watchCommandReviewConfigErrors()
}

// Cleanup 关闭时调用：当前没有持有的资源。
func (s *System) Cleanup() {}

// Lang 返回当前语言（LangProvider 接口）。
func (s *System) Lang() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lang
}

// SetLanguage 前端调用，同步语言设置。前端传 i18next 的写法（"zh-CN"），后端各处按
// 小写码匹配（扩展 locales、AI 提示词语言、cago i18n 注册表都是 "zh-cn"），在这个边界
// 统一成小写一次。
func (s *System) SetLanguage(lang string) {
	s.mu.Lock()
	s.lang = strings.ToLower(lang)
	onChange := s.onLanguageChange
	s.mu.Unlock()
	if onChange != nil {
		onChange()
	}
}

// SetWindowAppearance 前端调用，把原生窗口外观（标题栏底色、macOS 全屏 hover
// 展示条等系统绘制背景）同步成应用内主题。原生外观不跟随 CSS 主题，应用配了
// 夜间模式而系统是亮色时需要显式同步；非 darwin 平台是空操作。
func (s *System) SetWindowAppearance(dark bool) {
	macbtn.SetWindowAppearance(dark)
}

// SetLanguageChangeCallback 注册语言切换回调（main.go：重建原生应用菜单）。
//
//wails:ignore
func (s *System) SetLanguageChangeCallback(fn func()) {
	s.mu.Lock()
	s.onLanguageChange = fn
	s.mu.Unlock()
}

// GetLanguage 返回当前语言。
func (s *System) GetLanguage() string {
	return s.Lang()
}

// ActivateWindow 把窗口拉到前台（WindowActivator 接口；审批弹窗等场景调用）。
func (s *System) ActivateWindow() {
	if s.ctx == nil {
		return
	}
	if windowOps.IsMinimised(s.ctx) {
		windowOps.Unminimise(s.ctx)
	}
	windowOps.Show(s.ctx)
	windowOps.SetAlwaysOnTop(s.ctx, true)
	windowOps.SetAlwaysOnTop(s.ctx, false)
}

// OnSecondInstanceLaunch 第二个实例启动时激活当前窗口。
func (s *System) OnSecondInstanceLaunch() {
	s.ActivateWindow()
}
