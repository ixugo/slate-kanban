package kanbandb

import (
	"context"
	"github.com/ixugo/goddd/pkg/orm"
	"slate-kanban/internal/core/kanban"
)

// TimedTest 对应独立的计时记录，和评论分开维护。
type TimedTest DB

// TimedTest 返回本库的计时存储。
func (d DB) TimedTest() kanban.TimedTestStorer { return TimedTest(d) }

// WithTx 让读取和写入共享同一看板事务。
func (d TimedTest) WithTx(tx orm.Tx) kanban.TimedTestStorer { return TimedTest{db: orm.GormDB(tx)} }

// Find 使用运行主键或同卡请求唯一索引，不扫描历史记录。未命中返回零值。
func (d TimedTest) Find(ctx context.Context, card int64, request, id string) (kanban.TimedTest, error) {
	var row kanban.TimedTest
	query := d.db.WithContext(ctx).Where("card_id = ?", card)
	if id != "" {
		query = query.Where("id = ?", id)
	} else {
		query = query.Where("request = ?", request)
	}
	err := query.Limit(1).Find(&row).Error
	return row, err
}

// ListByCard 按任务索引读取运行记录。
func (d TimedTest) ListByCard(ctx context.Context, id int64) ([]kanban.TimedTest, error) {
	var rows []kanban.TimedTest
	err := d.db.WithContext(ctx).Where("card_id = ?", id).Find(&rows).Error
	return rows, err
}

// Save 写入新计时或其终态。
func (d TimedTest) Save(ctx context.Context, row *kanban.TimedTest) error {
	return d.db.WithContext(ctx).Save(row).Error
}

// DeleteByCard 在删除任务时一并回收计时。
func (d TimedTest) DeleteByCard(ctx context.Context, id int64) error {
	return d.db.WithContext(ctx).Where("card_id = ?", id).Delete(&kanban.TimedTest{}).Error
}

// DeleteByBoard 在删除项目时一并回收计时。
func (d TimedTest) DeleteByBoard(ctx context.Context, id int64) error {
	return d.db.WithContext(ctx).Where("board_id = ?", id).Delete(&kanban.TimedTest{}).Error
}
