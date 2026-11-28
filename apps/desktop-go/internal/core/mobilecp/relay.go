package mobilecp

// relay.go：桌面这一侧的可选中继客户端（默认关）。连接调度在后续切片实现；
// 现在 refreshRelay 只是挂钩，设置变化时调用，不发起任何连接。
func (s *Service) refreshRelay() {}
