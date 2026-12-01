//go:build linux

package notifycenter

import (
	"testing"
)

// 回归守护：CI/headless（无 D-Bus 会话总线）里必须报告不可用——注册
// wails notifications 服务会把整个应用启动拖死，这正是 e2e 自 11-17
// 全挂的根因。设了总线地址的桌面会话则可用。
func TestNotificationsAvailableRequiresSessionBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	if NotificationsAvailable() {
		t.Fatal("must report unavailable without a session bus")
	}

	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	if !NotificationsAvailable() {
		t.Fatal("must report available with a session bus address")
	}
}
