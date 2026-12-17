package kanbandb

import (
	"context"

	"github.com/ixugo/goddd/pkg/orm"

	"slate-kanban/internal/core/kanban"
)

var _ kanban.EngineerStorer = Engineer{}

// Engineer 是工程师和项目团队的数据库实现，和 DB 同一个底层结构，通过类型转换得到。
type Engineer DB

// WithTx 返回绑定到事务的副本。
func (d Engineer) WithTx(tx orm.Tx) kanban.EngineerStorer {
	return Engineer{db: orm.GormDB(tx)}
}

// Create 新增一个工程师。
func (d Engineer) Create(ctx context.Context, model *kanban.Engineer) error {
	return d.db.WithContext(ctx).Create(model).Error
}

// Save 把整个工程师写回数据库。model.ID 必须非零，否则 panic，防止 Save 变成新增或误改。
func (d Engineer) Save(ctx context.Context, model *kanban.Engineer) error {
	if model.ID == 0 {
		panic("kanbandb.Engineer.Save: model.ID is zero, primary key is required")
	}
	return d.db.WithContext(ctx).Save(model).Error
}

// GetByID 按主键读取工程师，不存在时返回 gorm 的 record not found。
func (d Engineer) GetByID(ctx context.Context, id int64) (*kanban.Engineer, error) {
	var out kanban.Engineer
	if err := d.db.WithContext(ctx).First(&out, id).Error; err != nil {
		return nil, err
	}
	return &out, nil
}

// List 返回全部工程师，雪藏的排在最后，其余按主键升序。没有工程师时返回空切片。
func (d Engineer) List(ctx context.Context) ([]*kanban.Engineer, error) {
	items := make([]*kanban.Engineer, 0)
	if err := d.db.WithContext(ctx).Order("shelved ASC, id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// ListByBoard 返回看板团队里的工程师，雪藏的排在最后，其余按团队顺序、主键升序。没有成员时返回空切片。
func (d Engineer) ListByBoard(ctx context.Context, boardID int64) ([]*kanban.Engineer, error) {
	items := make([]*kanban.Engineer, 0)
	err := d.db.WithContext(ctx).
		Select("board_team.id, engineers.name AS role_name, board_team.engineer_id AS role_id, board_team.nickname AS name, board_team.created_at, board_team.updated_at, engineers.kind, engineers.prompt, engineers.avatar, engineers.shelved").
		Joins("JOIN board_team ON board_team.engineer_id = engineers.id").
		Where("board_team.board_id = ?", boardID).
		Order("engineers.shelved ASC, board_team.sort ASC, board_team.id ASC").
		Find(&items).Error
	if err != nil {
		return nil, err
	}
	return items, nil
}

// BoardIDsOf 返回工程师所在团队的看板主键，按主键升序。
func (d Engineer) BoardIDsOf(ctx context.Context, engineerID int64) ([]int64, error) {
	ids := make([]int64, 0)
	err := d.db.WithContext(ctx).Model(&kanban.BoardEngineer{}).
		Distinct("board_id").Where("engineer_id = ?", engineerID).Order("board_id ASC").Pluck("board_id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Bind 把工程师加入看板团队，每次生成独立的成员主键。
func (d Engineer) Bind(ctx context.Context, model *kanban.BoardEngineer) error {
	return d.db.WithContext(ctx).Create(model).Error
}

// Unbind 把工程师移出看板团队，返回他原来是否在团队里。
func (d Engineer) Unbind(ctx context.Context, boardID, engineerID int64) (bool, error) {
	res := d.db.WithContext(ctx).Where("board_id = ? AND id = ?", boardID, engineerID).Delete(&kanban.BoardEngineer{})
	return res.RowsAffected > 0, res.Error
}

// UnbindAll 清空看板的团队，工程师本人不受影响。
func (d Engineer) UnbindAll(ctx context.Context, boardID int64) error {
	return d.db.WithContext(ctx).Where("board_id = ?", boardID).Delete(&kanban.BoardEngineer{}).Error
}
