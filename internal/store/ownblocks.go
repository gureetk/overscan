// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Orders, and blocks by time of day, of the channels of the household's own
// (D163).

// AllDays is OwnBlock.Days for every day of the week.
const AllDays = 127

// week is the minutes of a week, from Monday's midnight.
const week = 7 * 24 * 60

// spans returns the minutes of the week that a block holds, from Monday's
// midnight, as pairs of from and to; a span that runs past Sunday's
// midnight goes on from Monday's.
func (b OwnBlock) spans() [][2]int {
	long := (b.Stop - b.Start + 24*60) % (24 * 60)
	var out [][2]int
	for d := range 7 {
		if b.Days&(1<<d) == 0 {
			continue
		}
		from := d*24*60 + b.Start
		to := from + long
		if to <= week {
			out = append(out, [2]int{from, to})
		} else {
			out = append(out, [2]int{from, week}, [2]int{0, to - week})
		}
	}
	return out
}

// overlaps reports whether two blocks hold some time of the same week.
func (b OwnBlock) overlaps(o OwnBlock) bool {
	for _, x := range b.spans() {
		for _, y := range o.spans() {
			if x[0] < y[1] && y[0] < x[1] {
				return true
			}
		}
	}
	return false
}

// checkBlock checks a block's settings: a name, at least one day, times
// within the day that differ, and an order.
func checkBlock(b OwnBlock) error {
	bad := func(text string) error { return &PickError{Text: text} }
	switch {
	case strings.TrimSpace(b.Name) == "" || len([]rune(b.Name)) > MaxOwnName:
		return bad(fmt.Sprintf("A block's name is 1 to %d characters.", MaxOwnName))
	case b.Days <= 0 || b.Days > AllDays:
		return bad("A block plays on one day of the week or more.")
	case b.Start < 0 || b.Start >= 24*60 || b.Stop < 0 || b.Stop >= 24*60:
		return bad("A block starts and ends at a time of day, from 00:00 to 23:59.")
	case b.Start == b.Stop:
		return bad("A block ends at another time than it starts.")
	case !ValidOrder(b.Order):
		return bad("A block plays in the order listed, shuffled, or with its shows mixed.")
	}
	return nil
}

// ownBlocks returns an own channel's blocks, by the time they start, with
// how many picks each has.
func (s *Store) ownBlocks(ctx context.Context, id int64) ([]OwnBlock, error) {
	return ownBlocksOf(ctx, s.db, id)
}

// rowsQuerier is a database or a transaction, that ownBlocksOf reads.
type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func ownBlocksOf(ctx context.Context, q rowsQuerier, id int64) ([]OwnBlock, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT b.id, b.name, b.days, b.start, b.stop, b.on_time, b.play_order,
			(SELECT count(*) FROM own_channel_picks p WHERE p.channel_id = b.channel_id AND p.block = b.id)
		FROM own_blocks b WHERE b.channel_id = ? ORDER BY b.start, b.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OwnBlock{}
	for rows.Next() {
		var b OwnBlock
		if err := rows.Scan(&b.ID, &b.Name, &b.Days, &b.Start, &b.Stop, &b.OnTime, &b.Order, &b.PickCount); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// changeBlocks runs fn on an own channel's blocks in a transaction, checks
// that what it leaves has no two blocks at the same time, and lays the
// schedule out again from the end of the programme on at at.
func (s *Store) changeBlocks(ctx context.Context, id int64, at time.Time, fn func(tx *sql.Tx) error) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE own_channels SET changed_at = ? WHERE id = ?", formatTime(at), id)
		if err == nil {
			err = mustAffect(res)
		}
		if err == nil {
			err = fn(tx)
		}
		if err != nil {
			return err
		}
		blocks, err := ownBlocksOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(blocks) > MaxOwnBlocks {
			return &PickError{Text: fmt.Sprintf("A channel has at most %d blocks.", MaxOwnBlocks)}
		}
		for i, a := range blocks {
			for _, b := range blocks[i+1:] {
				if a.overlaps(b) {
					return &PickError{Text: fmt.Sprintf("The blocks %s and %s would play at the same time.", a.Name, b.Name)}
				}
			}
		}
		return dropAfterOn(ctx, tx, id, at)
	})
	var pe *PickError
	if err != nil && !errors.As(err, &pe) && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: blocks of own channel %d: %w", id, err)
	}
	return err
}

// AddOwnBlock adds a block to an own channel, with no picks, and returns
// its ID. A *PickError says what is wrong with its settings, or that it
// would play at the same time as another block; ErrNotFound that there is
// no such channel.
func (s *Store) AddOwnBlock(ctx context.Context, id int64, b OwnBlock, at time.Time) (int64, error) {
	if err := checkBlock(b); err != nil {
		return 0, err
	}
	var block int64
	err := s.changeBlocks(ctx, id, at, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `
			INSERT INTO own_blocks (channel_id, name, days, start, stop, on_time, play_order)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			id, strings.TrimSpace(b.Name), b.Days, b.Start, b.Stop, b.OnTime, b.Order).Scan(&block)
	})
	if err != nil {
		return 0, err
	}
	return block, nil
}

// ChangeOwnBlock changes a block's settings, as AddOwnBlock checks them;
// ErrNotFound says that the channel has no such block.
func (s *Store) ChangeOwnBlock(ctx context.Context, id int64, b OwnBlock, at time.Time) error {
	if err := checkBlock(b); err != nil {
		return err
	}
	return s.changeBlocks(ctx, id, at, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE own_blocks SET name = ?, days = ?, start = ?, stop = ?, on_time = ?, play_order = ?
			WHERE id = ? AND channel_id = ?`,
			strings.TrimSpace(b.Name), b.Days, b.Start, b.Stop, b.OnTime, b.Order, b.ID, id)
		if err == nil {
			err = mustAffect(res)
		}
		return err
	})
}

// RemoveOwnBlock removes a block of an own channel, with its picks;
// ErrNotFound says that the channel has no such block.
func (s *Store) RemoveOwnBlock(ctx context.Context, id, block int64, at time.Time) error {
	return s.changeBlocks(ctx, id, at, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM own_blocks WHERE id = ? AND channel_id = ?", block, id)
		if err == nil {
			err = mustAffect(res)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM own_channel_picks WHERE channel_id = ? AND block = ?", id, block)
		return err
	})
}

// CheckOwnOrder returns a *PickError unless order is one that a list plays
// in.
func CheckOwnOrder(order string) error {
	if !ValidOrder(order) {
		return &PickError{Text: "A list plays in the order listed, shuffled, or with its shows mixed."}
	}
	return nil
}

// SetOwnOrder sets the order in which an own channel's main list plays,
// and lays its schedule out again from the end of the programme on at at.
func (s *Store) SetOwnOrder(ctx context.Context, id int64, order string, at time.Time) error {
	if err := CheckOwnOrder(order); err != nil {
		return err
	}
	return s.changeBlocks(ctx, id, at, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE own_channels SET play_order = ? WHERE id = ?", order, id)
		return err
	})
}
