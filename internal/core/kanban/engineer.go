package kanban

import (
	"context"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ixugo/goddd/pkg/orm"
)

// EngineerStorer 是工程师和项目团队的数据持久化接口。
type EngineerStorer interface {
	// WithTx 返回绑定到事务的副本，事务内的所有读写都必须用它。
	WithTx(orm.Tx) EngineerStorer
	// Create 新增一位工程师。
	Create(context.Context, *Engineer) error
	// Save 把整个工程师写回数据库。
	Save(context.Context, *Engineer) error
	// GetByID 按主键读取工程师，不存在时返回 orm 的 not found 错误。
	GetByID(context.Context, int64) (*Engineer, error)
	// List 返回全部工程师，雪藏的排在最后，其余按主键升序。
	List(context.Context) ([]*Engineer, error)
	// ListByBoard 返回看板团队里的工程师，雪藏的排在最后，其余按团队顺序、主键升序。
	ListByBoard(context.Context, int64) ([]*Engineer, error)
	// BoardIDsOf 返回工程师所在团队的看板主键，按主键升序。
	BoardIDsOf(context.Context, int64) ([]int64, error)
	// Bind 按岗位和花名创建新成员。
	Bind(context.Context, *BoardEngineer) error
	// Unbind 把工程师移出看板团队，返回他原来是否在团队里。
	Unbind(ctx context.Context, boardID, engineerID int64) (bool, error)
	// UnbindAll 清空看板的团队，用于删除看板；工程师本人不受影响。
	UnbindAll(context.Context, int64) error
}

const (
	// maxBoardEngineers 一个项目的团队最多几位工程师，也就是最多几个并发名额。
	maxBoardEngineers = 20
	// maxEngineers 一共最多培养几位工程师，防止名册无限增长。
	maxEngineers = 200
	// maxEngineerNameLen 工程师名称的最大字符数，和数据库列长度一致。
	maxEngineerNameLen = 30
	// maxEngineerPromptLen 角色提示词的最大字符数。提示词会进入调度 agent 的上下文，所以不能无限长。
	maxEngineerPromptLen = 2000
	// maxEngineerAvatarLen 头像种子的最大字符数，和数据库列长度一致。
	maxEngineerAvatarLen = 32
)

// avatarSeedPattern 限定头像种子只能是字母、数字、下划线和连字符，防止塞进奇怪的内容。
var avatarSeedPattern = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)

// newAvatarSeed 生成一个随机的头像种子（8 位以内的 36 进制数字串）。
func newAvatarSeed() string {
	return strconv.FormatUint(rand.Uint64N(1<<41), 36)
}

// validEngineerKind 判断类型是不是全栈、前端、后端、UI 或测试。
func validEngineerKind(kind string) bool {
	switch kind {
	case EngineerDev, EngineerFrontend, EngineerBackend, EngineerUI, EngineerReview:
		return true
	}
	return false
}

// checkEngineerFields 校验工程师的名称、类型、提示词和头像种子；名称和提示词已经去掉首尾空白。
func checkEngineerFields(name, kind, prompt, avatar string) error {
	if err := checkLine("工程师名称", name, 1, maxEngineerNameLen); err != nil {
		return err
	}
	if err := checkText("角色提示词", prompt, 1, maxEngineerPromptLen); err != nil {
		return err
	}
	if len(avatar) > maxEngineerAvatarLen || !avatarSeedPattern.MatchString(avatar) {
		return invalidf("头像种子只能是不超过 %d 位的字母、数字、下划线或连字符", maxEngineerAvatarLen)
	}
	if !validEngineerKind(kind) {
		return invalidf("工程师类型只能是 %s、%s、%s、%s 或 %s", EngineerDev, EngineerFrontend, EngineerBackend, EngineerUI, EngineerReview)
	}
	return nil
}

// sameEngineerName 判断两个名称是否算同名：不区分大小写。
func sameEngineerName(a, b string) bool {
	return strings.EqualFold(a, b)
}

// checkNameFree 确认名称没有被别的工程师用；self 是正在改名的工程师主键，新培养时传 0。
// 工程师总数有上限（maxEngineers），所以直接读全表比较。
func checkNameFree(all []*Engineer, name string, self int64) error {
	if slices.ContainsFunc(all, func(e *Engineer) bool { return e.ID != self && sameEngineerName(e.Name, name) }) {
		return invalidf("已经有叫 %s 的工程师", name)
	}
	return nil
}

// ListEngineers 返回全部工程师，雪藏的排在最后。人和 agent 都可以读。
func (c Core) ListEngineers(ctx context.Context) ([]*Engineer, error) {
	items, err := c.store.Engineer().List(ctx)
	if err != nil {
		return nil, wrapDB("读取工程师", err)
	}
	return items, nil
}

// CultivateEngineer 培养一位新工程师，只有人能操作。培养出来的工程师不属于任何项目，
// 要在项目团队里招募之后才会干活。
func (c Core) CultivateEngineer(ctx context.Context, actor Actor, in EngineerInput) (*Engineer, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	in.Name, in.Prompt, in.Avatar = strings.TrimSpace(in.Name), strings.TrimSpace(in.Prompt), strings.TrimSpace(in.Avatar)
	if err := checkEngineerFields(in.Name, in.Kind, in.Prompt, in.Avatar); err != nil {
		return nil, err
	}
	if in.Avatar == "" {
		in.Avatar = newAvatarSeed()
	}
	var out *Engineer
	err := c.run(ctx, 0, func(u *unit) error {
		all, err := u.engineer.List(ctx)
		if err != nil {
			return wrapDB("读取工程师", err)
		}
		if len(all) >= maxEngineers {
			return invalidf("最多培养 %d 位工程师", maxEngineers)
		}
		if err := checkNameFree(all, in.Name, 0); err != nil {
			return err
		}
		now := u.now()
		out = &Engineer{Name: in.Name, Kind: in.Kind, Prompt: in.Prompt, Avatar: in.Avatar, CreatedAt: now, UpdatedAt: now}
		if err := u.engineer.Create(ctx, out); err != nil {
			return wrapDB("培养工程师", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateEngineer 修改工程师的名称、类型、提示词、头像或雪藏状态，只有人能操作，只更新入参里出现的字段。
// 没有字段真的变化时直接返回当前工程师。他所在的每个项目都会写一条 board.updated 事件，
// 让守候这些看板的 agent 重新读取团队。
func (c Core) UpdateEngineer(ctx context.Context, actor Actor, id int64, in UpdateEngineerInput) (*Engineer, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	var out *Engineer
	err := c.run(ctx, 0, func(u *unit) error {
		e, err := u.engineer.GetByID(ctx, id)
		if err != nil {
			return mapNotFound(err, ErrEngineerNotFound, "读取工程师")
		}
		out = e
		all, err := u.engineer.List(ctx)
		if err != nil {
			return wrapDB("读取工程师", err)
		}
		changed, err := applyEngineerUpdate(e, in, all)
		if err != nil || !changed {
			return err
		}
		e.UpdatedAt = u.now()
		if err := u.engineer.Save(ctx, e); err != nil {
			return wrapDB("保存工程师", err)
		}
		return u.notifyTeams(ctx, actor, e.ID)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// applyEngineerUpdate 把入参里出现的字段写到工程师上并校验，返回有没有字段真的变化。
// 校验失败时工程师保持原样，因为所有字段都先算好再一起写入。
func applyEngineerUpdate(e *Engineer, in UpdateEngineerInput, all []*Engineer) (bool, error) {
	next := *e
	if in.Name != nil {
		next.Name = strings.TrimSpace(*in.Name)
	}
	if in.Kind != nil {
		next.Kind = *in.Kind
	}
	if in.Prompt != nil {
		next.Prompt = strings.TrimSpace(*in.Prompt)
	}
	if in.Avatar != nil {
		next.Avatar = strings.TrimSpace(*in.Avatar)
	}
	if in.Shelved != nil {
		next.Shelved = *in.Shelved
	}
	if err := checkEngineerFields(next.Name, next.Kind, next.Prompt, next.Avatar); err != nil {
		return false, err
	}
	if next.Avatar == "" {
		next.Avatar = e.Avatar
	}
	// 只在改名时查重：迁移前各看板里的同名工程师保留着，不能因此挡住他们改别的字段。
	if !sameEngineerName(next.Name, e.Name) {
		if err := checkNameFree(all, next.Name, e.ID); err != nil {
			return false, err
		}
	}
	changed := next != *e
	*e = next
	return changed, nil
}

// notifyTeams 给工程师所在的每个项目写一条 board.updated（fields 为 engineers）。
// 先按主键升序锁住这些看板再写事件：别的事务一次只锁一个看板，所以不会死锁，
// 同时保证每个看板的事件序号和提交顺序一致。项目数量是个位数到几十个。
func (u *unit) notifyTeams(ctx context.Context, actor Actor, engineerID int64) error {
	boardIDs, err := u.engineer.BoardIDsOf(ctx, engineerID)
	if err != nil {
		return wrapDB("读取工程师所在的项目", err)
	}
	for _, boardID := range boardIDs {
		if _, err := u.board.Lock(ctx, boardID); err != nil {
			return mapNotFound(err, ErrBoardNotFound, "锁定看板")
		}
	}
	for _, boardID := range boardIDs {
		if err := u.emitBoardUpdates(ctx, actor, boardID, []string{"engineers"}); err != nil {
			return err
		}
	}
	return nil
}

// RecruitEngineer creates an independent project slot for an existing role.
func (c Core) RecruitEngineer(ctx context.Context, actor Actor, boardID, roleID int64, nickname string) ([]*Engineer, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	var team []*Engineer
	err := c.run(ctx, boardID, func(u *unit) error {
		if _, err := u.engineer.GetByID(ctx, roleID); err != nil {
			return mapNotFound(err, ErrEngineerNotFound, "读取岗位")
		}
		nickname = strings.TrimSpace(nickname)
		if err := checkLine("花名", nickname, 1, maxEngineerNameLen); err != nil {
			return err
		}
		current, err := u.engineer.ListByBoard(ctx, boardID)
		if err != nil {
			return wrapDB("读取团队", err)
		}
		if len(current) >= maxBoardEngineers {
			return invalidf("一个项目的团队最多 %d 位工程师", maxBoardEngineers)
		}
		if slices.ContainsFunc(current, func(m *Engineer) bool { return sameEngineerName(m.Name, nickname) }) {
			return invalidf("团队里已经有叫 %s 的工程师", nickname)
		}
		if err := u.bindMember(ctx, boardID, roleID, nickname, len(current)); err != nil {
			return err
		}
		team, err = u.finishTeamChange(ctx, actor, boardID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return team, nil
}

func (u *unit) bindMember(ctx context.Context, boardID, roleID int64, nickname string, index int) error {
	now := u.now()
	if err := u.engineer.Bind(ctx, &BoardEngineer{BoardID: boardID, EngineerID: roleID, Nickname: nickname, Sort: int64(index + 1), CreatedAt: now, UpdatedAt: now}); err != nil {
		return wrapDB("招募团队成员", err)
	}
	return nil
}

// UnbindEngineer 把工程师从项目团队解绑，只有人能操作，返回解绑后的团队。
// 他在这个项目里的任务绑定和占用会被清掉；已经不在团队里时什么也不做。工程师本人不受影响。
func (c Core) UnbindEngineer(ctx context.Context, actor Actor, boardID, engineerID int64) ([]*Engineer, error) {
	if err := requireHuman(actor); err != nil {
		return nil, err
	}
	var team []*Engineer
	err := c.run(ctx, boardID, func(u *unit) error {
		removed, err := u.engineer.Unbind(ctx, boardID, engineerID)
		if err != nil {
			return wrapDB("解绑工程师", err)
		}
		if team, err = u.engineer.ListByBoard(ctx, boardID); err != nil {
			return wrapDB("读取团队", err)
		}
		if !removed {
			return nil
		}
		if err := u.unassignCards(ctx, boardID, map[int64]bool{engineerID: true}); err != nil {
			return err
		}
		team, err = u.finishTeamChange(ctx, actor, boardID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return team, nil
}

// finishTeamChange 团队变化后的收尾：刷新看板更新时间、写 board.updated 事件，返回最新团队。
func (u *unit) finishTeamChange(ctx context.Context, actor Actor, boardID int64) ([]*Engineer, error) {
	b, err := u.board.GetByID(ctx, boardID)
	if err != nil {
		return nil, mapNotFound(err, ErrBoardNotFound, "读取看板")
	}
	b.UpdatedAt = u.now()
	if err := u.board.Save(ctx, b); err != nil {
		return nil, wrapDB("保存看板", err)
	}
	team, err := u.engineer.ListByBoard(ctx, boardID)
	if err != nil {
		return nil, wrapDB("读取团队", err)
	}
	return team, u.emitBoardUpdates(ctx, actor, boardID, []string{"engineers"})
}

// unassignCards 把被解绑工程师的绑定和占用从看板的活跃任务上清掉，只保存真的变了的任务
// （版本加一，旧页面上的修改会被乐观锁挡住）。复杂度 O(任务数)，一个看板通常是几百个任务。
func (u *unit) unassignCards(ctx context.Context, boardID int64, gone map[int64]bool) error {
	cards, err := u.card.ListByBoard(ctx, boardID)
	if err != nil {
		return wrapDB("读取任务", err)
	}
	now := u.now()
	for _, card := range cards {
		if card.ArchivedAt != nil || (!gone[card.EngineerID] && !gone[card.ClaimEngineerID]) {
			continue
		}
		if gone[card.EngineerID] {
			card.EngineerID = 0
		}
		if gone[card.ClaimEngineerID] {
			card.ClaimEngineerID = 0
		}
		card.Version++
		card.UpdatedAt = now
		if err := u.card.Save(ctx, card); err != nil {
			return wrapDB("保存任务", err)
		}
	}
	return nil
}

// joinStarters 为新看板组建起步团队：按名称（不区分大小写）找已经培养好的同名工程师直接招募，
// 找不到才新培养一位，这样每个项目的起步成员是同一批人，不会无限复制出同名工程师。
// 返回团队，顺序就是入参顺序。
func (u *unit) joinStarters(ctx context.Context, boardID int64, starters []ProjectTemplateEngineer) ([]*Engineer, error) {
	all, err := u.engineer.List(ctx)
	if err != nil {
		return nil, wrapDB("读取工程师", err)
	}
	now := u.now()

	for i, s := range starters {
		roleName := s.RoleName
		if roleName == "" {
			roleName = s.Name
		}
		at := slices.IndexFunc(all, func(e *Engineer) bool { return sameEngineerName(e.Name, roleName) })
		var e *Engineer
		if at >= 0 {
			e = all[at]
		} else {
			avatar := s.Avatar
			if avatar == "" {
				avatar = newAvatarSeed()
			}
			e = &Engineer{Name: roleName, Kind: s.Kind, Prompt: s.Prompt, Avatar: avatar, CreatedAt: now, UpdatedAt: now}
			if err := u.engineer.Create(ctx, e); err != nil {
				return nil, wrapDB("培养起步的工程师", err)
			}
			all = append(all, e)
		}
		if err := u.bindMember(ctx, boardID, e.ID, s.Name, i); err != nil {
			return nil, err
		}
	}
	return u.engineer.ListByBoard(ctx, boardID)
}

// Built-in templates share roles, but each project owns its two worker slots.
func (u *unit) seedEngineers(ctx context.Context, boardID int64) ([]*Engineer, error) {
	roles, err := u.engineer.List(ctx)
	if err != nil {
		return nil, wrapDB("读取岗位", err)
	}
	for seed, name := range []string{"Tom", "Jerry"} {
		kind := engineerSeedKinds[seed]
		text := seedEngineerTexts[seed]
		var role *Engineer
		for _, r := range roles {
			if r.Kind != kind {
				continue
			}
			if role == nil {
				role = r
			}
			if sameEngineerName(r.Name, text.Name) {
				role = r
				break
			}
		}
		if role == nil {
			now := u.now()
			role = &Engineer{Name: text.Name, Kind: kind, Prompt: text.Prompt, Avatar: newAvatarSeed(), CreatedAt: now, UpdatedAt: now}
			for n := 2; checkNameFree(roles, role.Name, 0) != nil; n++ {
				role.Name = text.Name + " " + strconv.Itoa(n)
			}
			if err := u.engineer.Create(ctx, role); err != nil {
				return nil, wrapDB("创建起步岗位", err)
			}
		}
		if err := u.bindMember(ctx, boardID, role.ID, name, seed); err != nil {
			return nil, err
		}
	}
	return u.engineer.ListByBoard(ctx, boardID)
}

// loadEngineers 把看板的团队读出来放到 b.Engineers 上。
func (c Core) loadEngineers(ctx context.Context, b *Board) error {
	items, err := c.store.Engineer().ListByBoard(ctx, b.ID)
	if err != nil {
		return wrapDB("读取团队", err)
	}
	b.Engineers = items
	b.Normalize()
	return nil
}

// checkEngineerID 确认工程师编号是这个看板团队里的研发类工程师（全栈、前端、后端、UI），0 表示不绑定。
// 任务上的绑定只用于研发，所以不接受测试。
func (u *unit) checkEngineerID(ctx context.Context, boardID, id int64) error {
	if id == 0 {
		return nil
	}
	items, err := u.engineer.ListByBoard(ctx, boardID)
	if err != nil {
		return wrapDB("读取团队", err)
	}
	i := slices.IndexFunc(items, func(e *Engineer) bool { return e.ID == id })
	if i < 0 {
		return invalidf("工程师 %d 不存在，或者不在这个项目的团队里", id)
	}
	if stageOf(items[i].Kind) != EngineerDev {
		return invalidf("任务只能绑定研发类工程师（全栈、前端、后端、UI），%s 是测试", items[i].Name)
	}
	return nil
}

// SeedDesktopRoster provisions the global pool, independent of project template membership.
func (c Core) SeedDesktopRoster(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := c.run(ctx, 0, func(u *unit) error {
		all, err := u.engineer.List(ctx)
		if err != nil || len(all) != 0 {
			return err
		}
		now := u.now()
		for seed, text := range seedEngineerTexts {
			name, kind, prompt := text.Name, engineerSeedKinds[seed], text.Prompt
			e := &Engineer{Name: name, Kind: kind, Prompt: prompt, Avatar: newAvatarSeed(), CreatedAt: now, UpdatedAt: now}
			if err := u.engineer.Create(ctx, e); err != nil {
				return err
			}
			ids = append(ids, e.ID)
		}
		return nil
	})
	return ids, err
}
