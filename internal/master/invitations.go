package master

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	consoleUserKind   = "console-user"
	consoleInviteKind = "console-invite"
	legacyConsoleUser = "owner"
	consoleInviteTTL  = 24 * time.Hour
)

type consoleUser struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	LoginName string    `json:"loginName,omitempty"`
	WechatKey string    `json:"wechatKey,omitempty"`
	Invited   bool      `json:"invited,omitempty"`
	JoinedAt  time.Time `json:"joinedAt,omitempty"`
}

type consoleInvite struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	ExpiresAt time.Time  `json:"expiresAt"`
	UsedAt    *time.Time `json:"usedAt,omitempty"`
}

func (a *wechatLogin) identityKey(userID string) string {
	return hash("wechat:" + a.config.AppID + ":" + userID)
}

func (s *Server) invitationRoutes() {
	s.route("GET /api/account/invitations", true, s.consoleMembers)
	s.route("POST /api/account/invitations", true, s.createInvitation)
	s.route("DELETE /api/account/invitations/{id}", true, s.revokeInvitation)
}

func (s *Server) consoleMembers(_ http.ResponseWriter, _ *http.Request) (any, error) {
	invites, err := list[consoleInvite](s.db, consoleInviteKind)
	if err != nil {
		return nil, err
	}
	users, err := list[consoleUser](s.db, consoleUserKind)
	if err != nil {
		return nil, err
	}
	type member struct {
		ID       string     `json:"id"`
		Name     string     `json:"name"`
		JoinedAt *time.Time `json:"joinedAt,omitempty"`
	}
	now := time.Now()
	active := []consoleInvite{}
	members := []member{}
	for _, invite := range invites {
		if invite.UsedAt == nil && invite.ExpiresAt.After(now) {
			active = append(active, invite)
		}
	}
	for _, user := range users {
		if user.ID == legacyConsoleUser && user.WechatKey == "" && user.JoinedAt.IsZero() {
			continue
		}
		entry := member{ID: user.ID, Name: user.Name}
		if !user.JoinedAt.IsZero() {
			entry.JoinedAt = &user.JoinedAt
		}
		members = append(members, entry)
	}
	return map[string]any{"enabled": s.wechat != nil && s.wechat.origin != nil, "invitations": active, "members": members}, nil
}

func (s *Server) createInvitation(_ http.ResponseWriter, r *http.Request) (any, error) {
	if s.wechat == nil || s.wechat.origin == nil {
		return nil, problem(409, "请先配置微信登录和控制台地址")
	}
	var input struct{ Name string }
	if err := read(r, &input); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 48 || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, problem(400, "请输入 1–48 个字符的成员名称")
	}
	token := secret(32)
	invite := consoleInvite{ID: hash(token), Name: name, ExpiresAt: time.Now().UTC().Add(consoleInviteTTL)}
	if err := put(s.db, consoleInviteKind, invite.ID, invite); err != nil {
		return nil, err
	}
	link := *s.wechat.origin
	link.Path = "/"
	link.Fragment = "invite?token=" + token
	return map[string]any{"url": link.String(), "expiresAt": invite.ExpiresAt}, nil
}

func (s *Server) revokeInvitation(_ http.ResponseWriter, r *http.Request) (any, error) {
	err := transaction(s.db, func(tx *sql.Tx) error {
		invite, err := load[consoleInvite](tx, consoleInviteKind, r.PathValue("id"))
		if err != nil {
			return err
		}
		if invite.UsedAt != nil {
			return problem(409, "邀请已经使用")
		}
		return remove(tx, consoleInviteKind, invite.ID)
	})
	return ok(), err
}

func activeInvitation(db queryer, key string) (consoleInvite, error) {
	invite, err := load[consoleInvite](db, consoleInviteKind, key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (invite.UsedAt != nil || !invite.ExpiresAt.After(time.Now())) {
		return consoleInvite{}, problem(409, "邀请已失效，请联系成员重新生成链接")
	}
	return invite, err
}

func invitationKey(db queryer, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	if len(token) != 43 {
		return "", problem(409, "邀请链接无效")
	}
	key := hash(token)
	_, err := activeInvitation(db, key)
	return key, err
}

func (s *Server) bindWechatIdentity(wxID, inviteKey string) (string, string) {
	key := s.wechat.identityKey(wxID)
	allowed := s.wechat.allowlist[wxID]
	status := "confirmed"
	var memberID string
	err := transaction(s.db, func(tx *sql.Tx) error {
		member, err := load[consoleUser](tx, consoleUserKind, key)
		name := "管理员"
		if errors.Is(err, sql.ErrNoRows) && allowed {
			owner, err := load[consoleUser](tx, consoleUserKind, legacyConsoleUser)
			if err != nil {
				return err
			}
			if owner.WechatKey == key {
				member = owner
			}
			name = owner.Name
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if inviteKey == "" && !allowed && !member.Invited {
			status = "denied"
			return nil
		}
		if inviteKey != "" && (member.ID != "" || allowed) {
			status = "already_joined"
			return nil
		}
		if member.ID == "" {
			member = consoleUser{ID: key, Name: name, WechatKey: key, JoinedAt: time.Now().UTC()}
			if inviteKey != "" {
				invite, err := activeInvitation(tx, inviteKey)
				var userError *apiError
				if errors.As(err, &userError) {
					status = "invite_invalid"
					return nil
				}
				if err != nil {
					return err
				}
				member.Name, member.Invited = invite.Name, true
				invite.UsedAt = &member.JoinedAt
				if err = put(tx, consoleInviteKind, invite.ID, invite); err != nil {
					return err
				}
			}
			if err = put(tx, consoleUserKind, member.ID, member); err != nil {
				return err
			}
		}
		memberID = member.ID
		return nil
	})
	if err != nil {
		return "", "unavailable"
	}
	return memberID, status
}
