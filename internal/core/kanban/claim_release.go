package kanban

import (
	"context"
	"errors"
	"time"
)

// ReleaseCardSnapshot 是释放租约事务落库后的任务版本与最大事件序号。
type ReleaseCardSnapshot struct {
	Version  int64
	EventSeq int64
	Changed  bool
}

// ReleaseCard 释放任务上的领取。agent 只能释放自己持有的，人可以收回任何任务的领取。
// 释放是幂等的：任务不存在、没有被领取都返回成功，也不写事件。
// 原持有者被人收回以后再写这张卡，会收到 409，从而知道自己已经不持有了。
func (c Core) ReleaseCard(ctx context.Context, actor Actor, cardID int64) (ReleaseCardSnapshot, error) {
	if err := requireWriter(actor); err != nil {
		return ReleaseCardSnapshot{}, err
	}
	boardID, err := c.boardOfCard(ctx, cardID)
	if errors.Is(err, ErrCardNotFound) {
		return ReleaseCardSnapshot{}, nil
	}
	if err != nil {
		return ReleaseCardSnapshot{}, err
	}
	var snap ReleaseCardSnapshot
	err = c.run(ctx, boardID, func(u *unit) error {
		card, err := u.loadCard(ctx, boardID, cardID)
		if errors.Is(err, ErrCardNotFound) {
			return nil // 在查看板和锁看板之间，别人已经删掉了
		}
		if err != nil {
			return err
		}
		var releaseErr error
		snap, releaseErr = u.releaseCard(ctx, actor, card)
		return releaseErr
	})
	return snap, err
}

// releaseCard 在事务里完成释放。持有者主动释放写 released，人收回写 revoked。
// 别的 agent 想释放：对方的租约还有效就拒绝；已经过期的领取在它看来本来就是空闲，什么都不做。
func (u *unit) releaseCard(ctx context.Context, actor Actor, card *Card) (ReleaseCardSnapshot, error) {
	if card.PeerLane != nil && actor.IsHuman() {
		if card.PeerLane.Active(u.now()) {
			if card.PeerLane.Cancelled {
				return ReleaseCardSnapshot{}, nil
			}
			card.PeerLane.Cancelled = true
			if err := u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}}); err != nil {
				return ReleaseCardSnapshot{}, err
			}
			return ReleaseCardSnapshot{Version: card.Version, EventSeq: u.touched[card.BoardID], Changed: true}, nil
		}
		if e := u.closePeerLaneLease(ctx, card); e != nil {
			return ReleaseCardSnapshot{}, e
		}
		card.PeerLane = nil
		card.AutoClaimAfter = u.now().Add(5 * time.Minute).UnixMilli()
		if err := u.saveCardChange(ctx, actor, card, EventCardUpdated, map[string]any{"fields": []string{"peer_lane"}}); err != nil {
			return ReleaseCardSnapshot{}, err
		}
		return ReleaseCardSnapshot{Version: card.Version, EventSeq: u.touched[card.BoardID], Changed: true}, nil
	}
	if card.ClaimedBy == "" {
		return ReleaseCardSnapshot{}, nil
	}
	why := releaseRevoked
	if actor.IsAgent() {
		if card.ReviewGuardCandidate() && card.ReviewLoop.GuardLeaseVersion != 0 && card.ClaimedBy == actor.Name {
			return ReleaseCardSnapshot{}, invalidf("守卫租约须用 release_review_guard 版本化释放")
		}
		if card.ClaimedBy != actor.Name {
			if claimActive(card, u.now()) {
				return ReleaseCardSnapshot{}, ErrNotHolder
			}
			return ReleaseCardSnapshot{}, nil
		}
		why = releaseReleased
	}
	if err := u.clearClaim(ctx, actor, card, why); err != nil {
		return ReleaseCardSnapshot{}, err
	}
	if why == releaseRevoked {
		card.AutoClaimAfter = u.now().Add(5 * time.Minute).UnixMilli()
	}
	if err := u.saveCard(ctx, actor, card); err != nil {
		return ReleaseCardSnapshot{}, err
	}
	return ReleaseCardSnapshot{
		Version:  card.Version,
		EventSeq: u.touched[card.BoardID],
		Changed:  true,
	}, nil
}
