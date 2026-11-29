package codinghandlers

import (
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/cli/accounts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Accounts = AccountService 的公开面（cliAccount.* 用到的部分）
type Accounts interface {
	List(kind string) ([]any, error)
	RefreshAll(kind string) *jsrt.Promise[[]any]
	SetDefault(kind, id string) (*util.Obj, error)
	Rename(id string, label any) (*util.Obj, error)
	Remove(id string, force bool) *jsrt.Promise[struct{}]
	// RemoveWith：o.StopExternal 时要带 o.StopPids（用户确认过的进程快照）
	RemoveWith(id string, o accounts.RemoveOpts) *jsrt.Promise[struct{}]
}

// AccountLogin = AccountLogin 的公开面
type AccountLogin interface {
	Start(kind string, accountID *string) *jsrt.Promise[*util.Obj]
	Input(id string, text any) bool
	Cancel(id string) bool
	OpenURL(raw string) (bool, error)
}

var (
	_ Accounts     = (*accounts.AccountService)(nil)
	_ AccountLogin = (*accounts.AccountLogin)(nil)
)

// AccountServices：getter 返回 nil（无类型）= 服务不可用
type AccountServices struct {
	Accounts func() Accounts
	Login    func() AccountLogin
}

// accountCodes：AccountError.code → 契约错误码
var accountCodes = map[string]string{
	"not-found":    "ACCOUNT_NOT_FOUND",
	"in-use":       "ACCOUNT_IN_USE",
	"no-account":   "ACCOUNT_NOT_FOUND",
	"unsupported":  "ACCOUNT_UNSUPPORTED",
	"unknown-live": "ACCOUNT_UNKNOWN_LIVE",
	// Nomi 之外还有 CLI 进程在用这个账号目录：data.pids 是它们的进程号，界面可以让用户选择结束它们再删除；
	// 用户确认后提交要带上这批进程号（stopExternal + stopPids），内核只结束它们，范围变了会再报这个错误
	"external-busy": "ACCOUNT_EXTERNAL_BUSY",
}

// accountCall = accountCall：AccountError 按契约错误码失败（ctx.fail），其余错误照常抛出
func accountCall(err error) {
	if err == nil {
		return
	}
	var ae *accounts.AccountError
	if errors.As(err, &ae) {
		if code, ok := accountCodes[ae.Code]; ok {
			ce := &contract.Error{Code: code, Message: ae.Message}
			if len(ae.Pids) > 0 {
				pids := make([]any, len(ae.Pids))
				for i, p := range ae.Pids {
					pids[i] = p
				}
				ce.Data = util.NewObj("pids", pids)
			}
			panic(ce)
		}
	}
	var t jsrt.JSThrow
	if errors.As(err, &t) {
		panic(t)
	}
	panic(jsrt.JSThrow{Message: err.Error()})
}

func awaitAccount[T any](p *jsrt.Promise[T]) T {
	v, err := jsrt.Await(p)
	accountCall(err)
	return v
}

// accountKind：解析账号种类（未知种类按普通异常抛出）
func accountKind(v any) string {
	k, err := accounts.ParseAccountKind(v)
	if err != nil {
		var t jsrt.JSThrow
		if errors.As(err, &t) {
			panic(t)
		}
		panic(jsrt.JSThrow{Message: err.Error()})
	}
	return k
}

func stopPidsToFloat64(pids []int64) []float64 {
	var out []float64
	for _, p := range pids {
		if p > 0 {
			out = append(out, float64(p))
		}
	}
	return out
}

// RegisterAccounts 挂上 cliAccount.*
func RegisterAccounts(r *contract.Router, s AccountServices) {
	acc := func() Accounts { return need(s.Accounts, "accounts") }
	login := func() AccountLogin { return need(s.Login, "accountLogin") }

	contract.CallTyped(r, gen.ProcCliAccountList, gilFn(func(in gen.CliAccountListInputT) (gen.CliAccountListOutputT, error) {
		kind := ""
		if in.Kind != nil && *in.Kind != "" {
			kind = accountKind(*in.Kind)
		}
		v, err := acc().List(kind)
		accountCall(err)
		out, err := contract.Transcode[gen.CliAccountListOutputT](v)
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountRefresh, gilFn(func(in gen.CliAccountRefreshInputT) (gen.CliAccountRefreshOutputT, error) {
		v := awaitAccount(acc().RefreshAll(accountKind(in.Kind)))
		out, err := contract.Transcode[gen.CliAccountRefreshOutputT](v)
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountSetDefault, gilFn(func(in gen.CliAccountSetDefaultInputT) (gen.CliAccountSetDefaultOutputT, error) {
		v, err := acc().SetDefault(accountKind(in.Kind), in.Id)
		accountCall(err)
		return contract.Transcode[gen.CliAccountSetDefaultOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliAccountRename, gilFn(func(in gen.CliAccountRenameInputT) (gen.CliAccountRenameOutputT, error) {
		v, err := acc().Rename(in.Id, in.Label)
		accountCall(err)
		return contract.Transcode[gen.CliAccountRenameOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliAccountRemove, gilFn(func(in gen.CliAccountRemoveInputT) (gen.CliAccountRemoveOutputT, error) {
		// 这个账号还开着登录（登录卡在浏览器那一步时常见）：先取消，登录用的 CLI 不再挡着删除
		if s.Login != nil {
			if l := s.Login(); l != nil {
				l.Cancel(in.Id)
			}
		}
		// stopPids：确认弹窗里列出生效的那批进程（ACCOUNT_EXTERNAL_BUSY 的 data.pids），内核只结束这几个
		awaitAccount(acc().RemoveWith(in.Id, accounts.RemoveOpts{
			Force:        derefBool(in.Force),
			StopExternal: derefBool(in.StopExternal),
			StopPids:     stopPidsToFloat64(in.StopPids),
		}))
		return nil, nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountLoginStart, gilFn(func(in gen.CliAccountLoginStartInputT) (gen.CliAccountLoginStartOutputT, error) {
		var id *string
		if in.AccountId != nil && *in.AccountId != "" {
			id = in.AccountId
		}
		v := awaitAccount(login().Start(accountKind(in.Kind), id))
		return contract.Transcode[gen.CliAccountLoginStartOutputT](v)
	}))
	contract.CallTyped(r, gen.ProcCliAccountLoginInput, gilFn(func(in gen.CliAccountLoginInputInputT) (gen.CliAccountLoginInputOutputT, error) {
		return login().Input(in.Id, in.Text), nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountLoginCancel, gilFn(func(in gen.CliAccountLoginCancelInputT) (gen.CliAccountLoginCancelOutputT, error) {
		return login().Cancel(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountOpenUrl, gilFn(func(in gen.CliAccountOpenUrlInputT) (gen.CliAccountOpenUrlOutputT, error) {
		ok, err := login().OpenURL(in.Url)
		throwIf(err)
		return ok, nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountNetworkGet, gilFn(func(gen.CliAccountNetworkGetInputT) (gen.CliAccountNetworkGetOutputT, error) {
		return cliNetworkState(), nil
	}))
	contract.CallTyped(r, gen.ProcCliAccountNetworkSet, gilFn(func(in gen.CliAccountNetworkSetInputT) (gen.CliAccountNetworkSetOutputT, error) {
		throwIf(cli.SetUseShellProxy(in.UseShellProxy))
		return gen.CliAccountNetworkSetOutput(cliNetworkState()), nil
	}))
}

func cliNetworkState() gen.CliAccountNetworkGetOutput {
	var proxy *string
	if p := cli.DetectedShellProxy(); p != "" {
		proxy = &p
	}
	return gen.CliAccountNetworkGetOutput{
		UseShellProxy: cli.UseShellProxy(),
		ShellProxy:    proxy,
	}
}
