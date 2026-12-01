//go:build linux

package notifycenter

import "os"

// NotificationsAvailable 报告当前环境能否使用系统通知。Linux 无会话总线
// （容器/CI/裸 WM 环境）时，wails notifications 服务的 Startup 会因连不上
// D-Bus 返回错误，而服务 Startup 错误会中止整个应用启动——此时必须跳过注册，
// 通知降级为空操作而不是拖死应用。桌面会话通常都会设置该变量（dbus-launch /
// systemd --user）；极少数未设但有总线的场景只是少通知，可接受。
func NotificationsAvailable() bool {
	return os.Getenv("DBUS_SESSION_BUS_ADDRESS") != ""
}
