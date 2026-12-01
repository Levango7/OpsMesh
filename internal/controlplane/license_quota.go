package controlplane

// license_quota.go 商业授权的**设备容量闸**（License.Devices 的技术执行点）。
//
// 问题：License.Devices 字段自签发起就存在，却长期只有"告知性"语义——
// license_gate.go 的 licenseSnapshot 里显式写着 devicesEnforced=false，
// 当时的理由是"强制策略需先定义超限后降级什么，那是产品决策不是技术决策"。
// D-9=A 决定按设备数分档定价后，这个理由不再成立：合同写"授权 N 台"、
// 实际签出去 N 台后还能继续纳管任意多台 ⇒ 计价与交付脱钩。
//
// 本文件只做**接线**（构造、注入、观测），计数口径与闸门语义在
// internal/licensing 包（有独立单测），本文件不重复实现规则。
//
// 执行策略（已拍板）：
//   - 只拦**新增纳管**，不动存量：已纳管的设备继续可用，不做破坏性锁死；
//   - 计数口径 = 已纳管设备（Managed=true）。网段发现产出的候选设备
//     （Managed=false）不计入——发现 ≠ 纳管；
//   - 社区版（无凭据）或凭据未写设备数 → 不限；
//   - --license-enforce-devices=false 可降级为只观测不拦截。

import (
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/licensing"
)

// newDeviceQuota 按授权状态构造设备容量闸。
//
// limit 取自已解析的授权凭据：优先用该环境的专属额度
// （License.DevicesByEnvironment[env]），未列出时回退到 License.Devices
// （每环境同额）。<=0 表示不限。
//
// 环境维度：计数只覆盖本实例环境内的已纳管设备——灾备环境的设备不与生产合并
// （客户按"生产 N 台 + 灾备 M 台"采购，两笔额度各自独立）。
//
// enforce 取自配置（默认 true）；社区版（未授权）没有设备上限概念，
// 但仍构造闸对象（limit=0 ⇒ 恒放行），让调用方无需区分 nil。
func newDeviceQuota(cfg *config.Config, lic *licenseState, src licensing.DeviceSource) *licensing.Quota {
	limit := 0
	environment := ""
	if cfg != nil {
		environment = cfg.Environment
	}
	if lic != nil {
		lic.mu.RLock()
		if lic.licensed {
			limit = licensedDeviceLimit(lic.license, environment)
		}
		lic.mu.RUnlock()
	}
	enforce := true
	if cfg != nil {
		enforce = cfg.LicenseEnforceDevices
	}
	return licensing.NewQuotaForEnvironment(src, limit, enforce, environment)
}

// licensedDeviceLimit 求某环境的授权设备数额度。
//
// 优先级：该环境的专属额度 > 凭据的通用额度（每环境同额）。
// 环境名为空（未配置 --environment）时只用通用额度。
func licensedDeviceLimit(lic *config.License, environment string) int {
	if lic == nil {
		return 0
	}
	if environment != "" && len(lic.DevicesByEnvironment) > 0 {
		if n, ok := lic.DevicesByEnvironment[environment]; ok {
			return n
		}
	}
	return lic.Devices
}

// deviceQuotaOf 返回本 Server 的设备容量闸（未构造时返回 nil，调用方须容错）。
func (s *Server) deviceQuotaOf() *licensing.Quota {
	if s == nil {
		return nil
	}
	return s.deviceQuota
}

// environmentName 返回本实例的环境标识（生产/灾备等）。
//
// 未配置时回退 "production"（与 config 的 flag 默认值一致）——
// 环境标识只影响授权计数口径，回退值必须与配置默认一致，否则会出现
// "控制面打标 production、闸门按空环境统计"的口径错位。
func (s *Server) environmentName() string {
	if s == nil || s.cfg == nil || s.cfg.Environment == "" {
		return config.DefaultEnvironment
	}
	return s.cfg.Environment
}
