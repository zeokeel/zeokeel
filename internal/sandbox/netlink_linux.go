package sandbox

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// 沙箱 netns 内 guest 侧网络配置（纯 Go netlink，默认 Exec 使用；不依赖 rootfs 内 ip/nsenter）：
//   - 拉起 guest veth 与 lo（ioctl SIOCSIFFLAGS）；
//   - RTM_NEWADDR 配置 GuestIP/30；
//   - RTM_NEWROUTE 配置默认路由 via GatewayIP dev GuestVeth。
//
// 由 init 在收到父进程放行信号（fd3 同步字节 = networkReady）后、清空能力/降权之前执行；此时父进程已完成
// veth 创建与对端移入（ip link set guest netns <pid>），guest 接口在本 netns 内可见。
// 仅使用 IPv4 /30（与 NetPlan 对齐）。

const (
	rtmNewAddr  = 20 // RTM_NEWADDR
	rtmNewRoute = 24 // RTM_NEWROUTE
	rtmNewLink  = 16 // RTM_NEWLINK
	rtmSetLink  = 19 // RTM_SETLINK

	iflaNetNSPID = 19 // IFLA_NET_NS_PID

	rtmFRequest = 0x1
	rtmFAck     = 0x4
	rtmFCreate  = 0x400
	rtmFExcl    = 0x200

	ifaAddress = 1
	ifaLocal   = 2
	rtaOIF     = 4
	rtaGateway = 5

	rtTableMain   = 254
	rtProtoBoot   = 3
	rtScopeUniv   = 0
	rtnUnicast    = 1
	nlmsgNoop     = 1
	nlmsgError    = 2
	nlmsgDone     = 3
	nlmsgHdrLen   = 16
	netlinkRoute  = 0
	nlAlignTo     = 4
	netlinkRecvTo = 5 * time.Second
)

// align4 向上对齐到 4 字节（netlink 属性/消息对齐）。
func align4(n int) int { return (n + nlAlignTo - 1) &^ (nlAlignTo - 1) }

// appendNlAttr 追加一个 rtattr（Len 含头、data 补齐到 4 字节）。
func appendNlAttr(dst []byte, typ uint16, data []byte) []byte {
	l := 4 + len(data)
	padded := align4(l)
	start := len(dst)
	dst = append(dst, make([]byte, padded)...)
	binary.LittleEndian.PutUint16(dst[start:start+2], uint16(l))
	binary.LittleEndian.PutUint16(dst[start+2:start+4], typ)
	copy(dst[start+4:start+4+len(data)], data)
	return dst
}

// newNlMsg 组装一条 netlink 请求（NLMSG_HDRLEN=16 + payload）。
func newNlMsg(msgType, flags uint16, seq uint32, payload []byte) []byte {
	total := nlmsgHdrLen + len(payload)
	b := make([]byte, align4(total))
	binary.LittleEndian.PutUint32(b[0:4], uint32(total))
	binary.LittleEndian.PutUint16(b[4:6], msgType)
	binary.LittleEndian.PutUint16(b[6:8], flags)
	binary.LittleEndian.PutUint32(b[8:12], seq)
	binary.LittleEndian.PutUint32(b[12:16], 0) // pid 由内核填
	copy(b[nlmsgHdrLen:], payload)
	return b
}

// nlTalk 发送一条 rtnetlink 请求并等待 ACK；内核返回 errno 时映射为 syscall.Errno。
func nlTalk(fd int, msg []byte, seq uint32) error {
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return fmt.Errorf("netlink 发送失败: %w", err)
	}
	buf := make([]byte, 8192)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return fmt.Errorf("netlink 接收失败: %w", err)
		}
		off := 0
		for off+nlmsgHdrLen <= n {
			l := int(binary.LittleEndian.Uint32(buf[off : off+4]))
			typ := binary.LittleEndian.Uint16(buf[off+4 : off+6])
			rseq := binary.LittleEndian.Uint32(buf[off+8 : off+12])
			if l < nlmsgHdrLen || off+l > n {
				return fmt.Errorf("netlink 响应长度非法: %d（剩余 %d）", l, n-off)
			}
			switch typ {
			case nlmsgError:
				if l < nlmsgHdrLen+4 {
					return fmt.Errorf("netlink NLMSG_ERROR 过短: %d", l)
				}
				code := int32(binary.LittleEndian.Uint32(buf[off+nlmsgHdrLen : off+nlmsgHdrLen+4]))
				if code == 0 {
					return nil
				}
				return syscall.Errno(-code)
			case nlmsgDone:
				return nil
			case nlmsgNoop:
				// 忽略
			default:
				if rseq == seq {
					// 非 ACK 的数据消息（本实现只发 ACK 请求）：继续等 ACK。
				}
			}
			off += align4(l)
		}
	}
}

func openRouteSocket() (int, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, netlinkRoute)
	if err != nil {
		return -1, fmt.Errorf("创建 netlink 路由 socket 失败: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("绑定 netlink socket 失败: %w", err)
	}
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: int64(netlinkRecvTo / time.Second), Usec: int64((netlinkRecvTo % time.Second) / time.Microsecond)})
	return fd, nil
}

// setIfaceUp 用 ioctl SIOCSIFFLAGS 拉起接口（lo 与 guest veth）。
func setIfaceUp(name string) error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("创建 ioctl socket 失败: %w", err)
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq(name)
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("读取接口 %q 标志失败: %w", name, err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP | unix.IFF_RUNNING)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("拉起接口 %q 失败: %w", name, err)
	}
	return nil
}

// nlAddIPv4Addr 在指定接口上添加 IPv4 地址（RTM_NEWADDR；EEXIST 视为已存在/幂等成功）。
func nlAddIPv4Addr(ifindex int, ip net.IP, prefix int) error {
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("非 IPv4 地址: %v", ip)
	}
	if prefix < 1 || prefix > 32 {
		return fmt.Errorf("前缀非法: %d", prefix)
	}
	payload := make([]byte, 8)
	payload[0] = unix.AF_INET
	payload[1] = byte(prefix)
	payload[2] = 0
	payload[3] = 0
	binary.LittleEndian.PutUint32(payload[4:8], uint32(ifindex))
	payload = appendNlAttr(payload, ifaLocal, ip4)
	payload = appendNlAttr(payload, ifaAddress, ip4)
	const seq = 1
	msg := newNlMsg(rtmNewAddr, rtmFRequest|rtmFAck|rtmFCreate|rtmFExcl, seq, payload)
	fd, err := openRouteSocket()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := nlTalk(fd, msg, seq); err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return nil
		}
		return fmt.Errorf("netlink 配置地址 %s/%d 失败: %w", ip4.String(), prefix, err)
	}
	return nil
}

// nlMoveLinkToPID 把接口 name 移入进程 pid 的网络命名空间（RTM_SETLINK + IFLA_NET_NS_PID）。
// 内核按 PID 取命名空间，只要求目标 netns 所属 userns 内的 CAP_NET_ADMIN；不像打开 /proc/<pid>/ns/net 那样
// 需要 CAP_SYS_PTRACE（Docker 默认不给，ADR-496）。
func nlMoveLinkToPID(name string, pid int) error {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("找不到接口 %q: %w", name, err)
	}
	if pid <= 0 {
		return fmt.Errorf("进程号非法: %d", pid)
	}
	payload := make([]byte, 16) // ifinfomsg：family、pad、type、index、flags、change
	binary.LittleEndian.PutUint32(payload[4:8], uint32(iface.Index))
	nsPID := make([]byte, 4)
	binary.LittleEndian.PutUint32(nsPID, uint32(pid))
	payload = appendNlAttr(payload, iflaNetNSPID, nsPID)
	const seq = 1
	msg := newNlMsg(rtmSetLink, rtmFRequest|rtmFAck, seq, payload)
	fd, err := openRouteSocket()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := nlTalk(fd, msg, seq); err != nil {
		return fmt.Errorf("netlink 把 %s 移入进程 %d 的网络命名空间失败: %w", name, pid, err)
	}
	return nil
}

// nlAddDefaultRoute 添加 IPv4 默认路由（RTM_NEWROUTE via gateway dev ifindex；EEXIST 视为已存在/幂等成功）。
func nlAddDefaultRoute(ifindex int, gateway net.IP) error {
	gw4 := gateway.To4()
	if gw4 == nil {
		return fmt.Errorf("网关非 IPv4 地址: %v", gateway)
	}
	payload := make([]byte, 12)
	payload[0] = unix.AF_INET // family
	payload[1] = 0            // dst_len（默认路由）
	payload[2] = 0            // src_len
	payload[3] = 0            // tos
	payload[4] = rtTableMain
	payload[5] = rtProtoBoot
	payload[6] = rtScopeUniv
	payload[7] = rtnUnicast
	binary.LittleEndian.PutUint32(payload[8:12], 0) // flags
	payload = appendNlAttr(payload, rtaGateway, gw4)
	oif := make([]byte, 4)
	binary.LittleEndian.PutUint32(oif, uint32(ifindex))
	payload = appendNlAttr(payload, rtaOIF, oif)
	const seq = 2
	msg := newNlMsg(rtmNewRoute, rtmFRequest|rtmFAck|rtmFCreate|rtmFExcl, seq, payload)
	fd, err := openRouteSocket()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := nlTalk(fd, msg, seq); err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return nil
		}
		return fmt.Errorf("netlink 配置默认路由 via %s 失败: %w", gw4.String(), err)
	}
	return nil
}

// configureGuestNetwork 在沙箱 netns 内配置 guest 侧网络（由 init 在父进程放行网络同步后调用）：
// 等待 guest veth 出现 → lo/guest veth up → 配 /30 地址 → 配默认路由 → 校验接口 up 且地址已生效。
func configureGuestNetwork(plan *NetPlan) error {
	if err := validateNetworkSpec(plan); err != nil {
		return fmt.Errorf("网络规划非法: %w", err)
	}
	// 父进程在放行前已 `ip link set guest netns <pid>`；接口应已出现；短暂重试兜底内核可见性延迟。
	var iface *net.Interface
	var err error
	for i := 0; i < 100; i++ {
		iface, err = net.InterfaceByName(plan.GuestVeth)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("等待 guest veth %q 出现失败（父进程网络接入未完成？）: %w", plan.GuestVeth, err)
	}
	if err := setIfaceUp("lo"); err != nil {
		return fmt.Errorf("拉起 lo 失败: %w", err)
	}
	if err := setIfaceUp(iface.Name); err != nil {
		return fmt.Errorf("拉起 guest veth %q 失败: %w", iface.Name, err)
	}
	guestIP := net.ParseIP(plan.GuestIP)
	if err := nlAddIPv4Addr(iface.Index, guestIP, plan.PrefixLen); err != nil {
		return err
	}
	if err := nlAddDefaultRoute(iface.Index, net.ParseIP(plan.GatewayIP)); err != nil {
		return err
	}
	// 校验：接口 up 且地址已挂到 guest veth（防止 netlink 静默失败/被策略丢弃）。
	check, err := net.InterfaceByName(plan.GuestVeth)
	if err != nil {
		return fmt.Errorf("校验 guest veth 失败: %w", err)
	}
	if check.Flags&net.FlagUp == 0 {
		return fmt.Errorf("guest veth %q 未处于 up 状态（flags=%v）", plan.GuestVeth, check.Flags)
	}
	addrs, err := check.Addrs()
	if err != nil {
		return fmt.Errorf("读取 guest veth 地址失败: %w", err)
	}
	found := false
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.Equal(guestIP) {
			if ones, bits := ipn.Mask.Size(); ones == plan.PrefixLen && bits == 32 {
				found = true
				break
			}
		}
	}
	if !found {
		return fmt.Errorf("guest veth %q 未找到地址 %s/%d（实际 %v）", plan.GuestVeth, plan.GuestIP, plan.PrefixLen, addrs)
	}
	return nil
}
