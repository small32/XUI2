package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
	"xui/database"
	"xui/database/model"
	"xui/util/common"

	"gorm.io/gorm"
)

const agentMonthKey = "agentConfirmedMonth"

var agentMonthlyMu sync.Mutex

func nextMonth(month int) int {
	year, m := month/100, month%100
	if m == 12 {
		return (year+1)*100 + 1
	}
	return year*100 + m + 1
}

func previousMonth(t time.Time) int {
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return TrafficYyyymm(first.AddDate(0, 0, -1))
}

// ResetAgentTraffic returns the exact pre-reset counters. A monthly snapshot
// survives retries and manager outages; unknown periods are explicitly marked.
func ResetAgentTraffic(accountID, port, period int, operation string) (json.RawMessage, error) {
	agentMonthlyMu.Lock()
	defer agentMonthlyMu.Unlock()
	// A manager request can arrive before the first scheduled local rollover.
	now := time.Now().In(common.ShanghaiLocation)
	last := previousMonth(now)
	if period == last {
		if err := rollAgentMonth(now); err != nil {
			return nil, err
		}
	}
	var result json.RawMessage
	err := database.GetDB().Transaction(func(tx *gorm.DB) error {
		var prior model.AgentOperation
		if err := tx.Where("operation_id = ?", operation).First(&prior).Error; err == nil {
			result = json.RawMessage(prior.Result)
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if accountID <= 0 || (period != 0 && (period < 202001 || period > last || period%100 < 1 || period%100 > 12)) {
			return errors.New("无效的月结账号或月份")
		}
		var snap model.AgentMonthlySnapshot
		if period != 0 {
			err := tx.Where("account_id = ? AND yyyymm = ?", accountID, period).First(&snap).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if snap.Id == 0 && period < last {
				// Never charge today's counters to a historical month.
				snap.Missing = true
			}
		}
		if snap.Id == 0 && !snap.Missing {
			var in model.Inbound
			q := tx.Where("manager_account_id = ?", accountID)
			if period == 0 {
				q = q.Where("port = ?", port)
			}
			if err := q.First(&in).Error; err != nil {
				return err
			}
			snap = model.AgentMonthlySnapshot{AccountID: accountID, Yyyymm: period, Port: in.Port, Up: in.Up, Down: in.Down, ResetAt: time.Now().Unix()}
			if period != 0 {
				if !in.MonthlyReset {
					return errors.New("账号不是按月计费")
				}
				if err := tx.Create(&snap).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&in).UpdateColumns(map[string]interface{}{"up": 0, "down": 0}).Error; err != nil {
				return err
			}
		}
		b, _ := json.Marshal(map[string]interface{}{"up": snap.Up, "down": snap.Down, "missing": snap.Missing, "port": port})
		result = b
		return tx.Create(&model.AgentOperation{OperationID: operation, Kind: "traffic-reset", Result: string(b)}).Error
	})
	return result, err
}

// Agents roll over counters locally even if the manager is temporarily down.
// The manager later fetches the same durable snapshots via the reset API.
func MaybeAgentMonthlyReset() error {
	agentMonthlyMu.Lock()
	defer agentMonthlyMu.Unlock()
	return rollAgentMonth(time.Now().In(common.ShanghaiLocation))
}

// Caller holds agentMonthlyMu. Commit snapshots, counters and checkpoint together.
func rollAgentMonth(now time.Time) error {
	current := TrafficYyyymm(now)
	var row model.Setting
	err := database.GetDB().Where("key = ?", agentMonthKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return setValue(database.GetDB(), agentMonthKey, strconv.Itoa(current))
	}
	if err != nil {
		return err
	}
	confirmed, err := strconv.Atoi(row.Value)
	if err != nil {
		return err
	}
	if confirmed < 202001 || confirmed%100 < 1 || confirmed%100 > 12 || confirmed > current {
		return fmt.Errorf("异常的月结月份 %d", confirmed)
	}
	if confirmed == current {
		return nil
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var accounts []model.Inbound
		if err := tx.Where("manager_account_id > 0 AND monthly_reset = ?", true).Find(&accounts).Error; err != nil {
			return err
		}
		last := previousMonth(now)
		for _, in := range accounts {
			var existing []model.AgentMonthlySnapshot
			if err := tx.Where("account_id = ? AND yyyymm BETWEEN ? AND ?", in.ManagerAccountID, confirmed, last).Find(&existing).Error; err != nil {
				return err
			}
			seen := map[int]bool{}
			for _, snap := range existing {
				seen[snap.Yyyymm] = true
			}
			gap := false
			for period := confirmed; period < current; period = nextMonth(period) {
				if seen[period] {
					gap = false
					continue
				}
				gap = gap || period != last
				snap := model.AgentMonthlySnapshot{AccountID: in.ManagerAccountID, Yyyymm: period, Port: in.Port, ResetAt: now.Unix(), Missing: gap}
				if period == last {
					if gap {
						snap.UnallocatedUp, snap.UnallocatedDown = in.Up, in.Down
					} else {
						snap.Up, snap.Down = in.Up, in.Down
					}
					if err := tx.Model(&in).UpdateColumns(map[string]interface{}{"up": 0, "down": 0}).Error; err != nil {
						return err
					}
				}
				if err := tx.Create(&snap).Error; err != nil {
					return err
				}
			}
		}
		return setValue(tx, agentMonthKey, strconv.Itoa(current))
	})
}
