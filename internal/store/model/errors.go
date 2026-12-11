// errors.go 存储层共享的哨兵错误（TD-61）。
//
// 判据：同一错误被 memory 与 sql 两个后端的任一实现返回、任一调用方 errors.Is 比较，
// 否则两后端对"同一个错"给出不同值，调用方的 errors.Is 会漏判。
package model

import "errors"

// ErrRefreshTokenHashRequired 入参校验错误：TokenHash 为空时拒绝（主键不可空）。
//
// 原定义在 memory_refresh.go 而 sql_refresh.go 也在用（TD-61 上提中性层，单一来源）。
var ErrRefreshTokenHashRequired = errors.New("refresh token: tokenHash required")

// ErrNotFound 资源不存在（统一哨兵，替代 sql.ErrNoRows / 自定义 nil 判断）。
var ErrNotFound = errors.New("resource not found")

// ErrConflict 资源冲突（唯一约束、并发写入等）。
var ErrConflict = errors.New("resource conflict")

// ErrAlreadyExists 资源已存在（幂等创建、唯一索引冲突）。
var ErrAlreadyExists = errors.New("resource already exists")

// ErrInvalidArgument 参数无效（空指针、格式错误、范围越界等）。
var ErrInvalidArgument = errors.New("invalid argument")

// ErrUnauthorized 未认证或凭证无效。
var ErrUnauthorized = errors.New("unauthorized")

// ErrForbidden 无权限访问。
var ErrForbidden = errors.New("forbidden")

// ErrPreconditionFailed 先决条件失败（乐观锁、版本冲突等）。
var ErrPreconditionFailed = errors.New("precondition failed")

// ErrInternal 内部错误（存储后端异常、连接失败等）。
var ErrInternal = errors.New("internal error")

// ErrQuotaExceeded 配额超限（配额耗尽、限流触发）。
var ErrQuotaExceeded = errors.New("quota exceeded")

// ErrNotImplemented 功能未实现（存根、占位接口）。
var ErrNotImplemented = errors.New("not implemented")

// ErrUnavailable 服务不可用（熔断、降级、维护窗口）。
var ErrUnavailable = errors.New("service unavailable")
