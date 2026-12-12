package master

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

const memberAuditKind = "console-member-audit"

type memberChange struct {
	MemberID string    `json:"memberId"`
	ActorID  string    `json:"actorId"`
	Actor    string    `json:"actor"`
	Disabled bool      `json:"disabled"`
	Time     time.Time `json:"time"`
	Removed  int64     `json:"removed"`
}

// The operator must keep access. Verify the session inside this transaction so
// two members cannot disable one another at the same time.
func (s *Server) setMemberStatus(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Disabled *bool `json:"disabled"`
		Confirm  bool  `json:"confirm"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if in.Disabled == nil || !in.Confirm {
		return nil, problem(400, "请确认成员和操作")
	}
	var change memberChange
	err := transaction(s.db, func(tx *sql.Tx) error {
		actor, err := sessionUserID(tx, r)
		if err != nil {
			return err
		}
		user, err := load[consoleUser](tx, consoleUserKind, r.PathValue("id"))
		if err != nil {
			return err
		}
		if user.ID == actor {
			return problem(409, "不能停用自己的帐号")
		}
		if user.Disabled == *in.Disabled {
			return problem(409, "成员状态已变更，请刷新列表")
		}
		operator, err := load[consoleUser](tx, consoleUserKind, actor)
		if err != nil {
			return err
		}
		change = memberChange{MemberID: user.ID, ActorID: actor, Actor: operator.Name, Disabled: *in.Disabled, Time: time.Now().UTC()}
		if *in.Disabled {
			if err := s.protectLastLogin(tx, user); err != nil {
				return err
			}
			user.LastDisabled = &change.Time
			result, err := tx.Exec("DELETE FROM sessions WHERE user_id=?", user.ID)
			if err != nil {
				return err
			}
			change.Removed, err = result.RowsAffected()
			if err != nil {
				return err
			}
		}
		user.Disabled = *in.Disabled
		if err := put(tx, consoleUserKind, user.ID, user); err != nil {
			return err
		}
		return put(tx, memberAuditKind, id(), change)
	})
	return change, err
}

// A current session alone does not imply the operator can log in again, e.g.
// after disabling password login or changing the WeChat allowlist.
func (s *Server) protectLastLogin(tx *sql.Tx, target consoleUser) error {
	users, err := list[consoleUser](tx, consoleUserKind)
	if err != nil {
		return err
	}
	available := map[string]bool{}
	if s.passkeys != nil {
		keys, err := list[passkeyRecord](tx, passkeyKind)
		if err != nil {
			return err
		}
		for _, key := range keys {
			available[key.owner()] = true
		}
	}
	if enabled, err := passwordLoginEnabled(tx); err != nil {
		return err
	} else if enabled {
		credentials, err := list[passwordCredential](tx, passwordKind)
		if err != nil {
			return err
		}
		for _, credential := range credentials {
			available[credential.UserID] = true
		}
	}
	if s.wechat != nil {
		allowed := map[string]bool{}
		for wxID := range s.wechat.allowlist {
			allowed[s.wechat.identityKey(wxID)] = true
		}
		for _, user := range users {
			if user.WechatKey != "" && (user.Invited || allowed[user.WechatKey]) {
				available[user.ID] = true
			}
		}
	}
	if !available[target.ID] {
		return nil
	}
	for _, user := range users {
		if user.ID != target.ID && !user.Disabled && available[user.ID] {
			return nil
		}
	}
	return problem(409, "请保留至少一名可重新登录的成员，先为其他成员配置有效登录方式")
}

func checkMemberLogin(tx *sql.Tx, userID string, started time.Time) error {
	user, err := load[consoleUser](tx, consoleUserKind, userID)
	if errors.Is(err, sql.ErrNoRows) || user.Disabled || (user.LastDisabled != nil && !started.After(*user.LastDisabled)) {
		return problem(401, "帐号已停用或登录已失效")
	}
	return err
}
