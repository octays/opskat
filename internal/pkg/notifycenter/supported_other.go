//go:build !linux

package notifycenter

// NotificationsAvailable 在 macOS/Windows 恒为 true：系统通知总是可用。
func NotificationsAvailable() bool { return true }
