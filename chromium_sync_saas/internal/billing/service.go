package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/wimotek/chromium-sync-saas/internal/store"
)

// Quote describes buyer price, seller payout, and platform spread for renting a node.
type Quote struct {
	ChannelType     string `json:"channel_type"`
	SellerLevelCode string `json:"seller_level_code"`
	SellerHourUnits int64  `json:"seller_hour_units"`
	BuyerHourUnits  int64  `json:"buyer_hour_units"`
	SellerGBUnits   int64  `json:"seller_gb_units"`
	BuyerGBUnits    int64  `json:"buyer_gb_units"`
	PlatformFeeBps  int    `json:"platform_fee_bps"`
	SellerHourYuan  string `json:"seller_hour_yuan"`
	BuyerHourYuan   string `json:"buyer_hour_yuan"`
	SellerGBYuan    string `json:"seller_gb_yuan"`
	BuyerGBYuan     string `json:"buyer_gb_yuan"`
}

// Service implements lease pricing, periodic 60s billing ticks, level evaluation, promos, and recharge settlement.
type Service struct {
	store  *store.Store
	stopCh chan struct{}
}

func NewService(st *store.Store) *Service {
	svc := &Service{store: st, stopCh: make(chan struct{})}
	go svc.billingLoop()
	return svc
}

func (s *Service) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
}

// ComputeQuote calculates exact buyer/seller pricing using seller level bps & buyer plan/level discounts.
func (s *Service) ComputeQuote(node *store.Node, seller, buyer *store.User) Quote {
	baseHour := s.store.GetSettingInt64("market_base_hour_units", 5000)
	baseGB := s.store.GetSettingInt64("market_base_gb_units", 10000)
	if node.SellerPricePerHour > 0 {
		baseHour = node.SellerPricePerHour
	}
	if node.SellerPricePerGB > 0 {
		baseGB = node.SellerPricePerGB
	}

	channel := "reverse"
	if node.ConnType == "public_wss" || node.NetworkMode == "public_wss" {
		channel = "public_wss"
	}

	feeBps := int(s.store.GetSettingInt64("platform_fee_bps", 2000))
	sellerLevelCode := "lv1"
	if seller != nil {
		if lv, err := s.store.GetUserLevel(seller.LevelID); err == nil && lv != nil {
			sellerLevelCode = lv.Code
			if channel == "public_wss" {
				feeBps = lv.PublicWSSFeeBps
			} else {
				feeBps = lv.ReverseFeeBps
			}
		}
	}

	if buyer != nil {
		if plan, err := s.store.GetPlan(buyer.PlanID); err == nil && plan != nil {
			feeBps -= plan.PlatformFeeDiscountBps
		}
		if lv, err := s.store.GetUserLevel(buyer.LevelID); err == nil && lv != nil {
			feeBps -= lv.BuyerDiscountBps
		}
	}
	if feeBps < 200 {
		feeBps = 200 // minimum 2% platform spread floor
	}

	buyerHour := baseHour + (baseHour*int64(feeBps))/10000
	buyerGB := baseGB + (baseGB*int64(feeBps))/10000

	return Quote{
		ChannelType:     channel,
		SellerLevelCode: sellerLevelCode,
		SellerHourUnits: baseHour,
		BuyerHourUnits:  buyerHour,
		SellerGBUnits:   baseGB,
		BuyerGBUnits:    buyerGB,
		PlatformFeeBps:  feeBps,
		SellerHourYuan:  store.UnitsToYuanStr(baseHour),
		BuyerHourYuan:   store.UnitsToYuanStr(buyerHour),
		SellerGBYuan:    store.UnitsToYuanStr(baseGB),
		BuyerGBYuan:     store.UnitsToYuanStr(buyerGB),
	}
}

func (s *Service) billingLoop() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.SettleActiveLeases()
		}
	}
}

// SettleActiveLeases bills elapsed time & incremental bytes on all active leases.
func (s *Service) SettleActiveLeases() {
	leases, err := s.store.ListLeases(0, true)
	if err != nil {
		return
	}
	const gbBytes float64 = 1024 * 1024 * 1024
	for _, l := range leases {
		lastT, err := time.ParseInLocation("2006-01-02 15:04:05", l.LastBilledAt, time.Local)
		if err != nil {
			lastT = time.Now().Add(-60 * time.Second)
		}
		secDelta := int64(time.Since(lastT).Seconds())
		if secDelta < 10 {
			continue
		}
		bytesDelta := l.ConsumedBytes - l.BilledBytes
		if bytesDelta < 0 {
			bytesDelta = 0
		}

		buyerTimeCost := (l.BuyerHourUnits * secDelta) / 3600
		sellerTimeEarn := (l.SellerHourUnits * secDelta) / 3600
		buyerByteCost := int64((float64(bytesDelta) / gbBytes) * float64(l.BuyerGBUnits))
		sellerByteEarn := int64((float64(bytesDelta) / gbBytes) * float64(l.SellerGBUnits))

		totalBuyer := buyerTimeCost + buyerByteCost
		totalSeller := sellerTimeEarn + sellerByteEarn
		profit := totalBuyer - totalSeller
		if profit < 0 {
			profit = 0
		}

		if totalBuyer > 0 {
			_, debitErr := s.store.AdjustUserBalance(l.BuyerID, -totalBuyer, "lease_charge", l.ID, l.NodeID, profit,
				fmt.Sprintf("租约 #%d 周期计费 (%ds, %dB)", l.ID, secDelta, bytesDelta), false)
			if debitErr != nil {
				log.Printf("[Billing] Lease #%d buyer #%d balance exhausted, terminating lease", l.ID, l.BuyerID)
				_ = s.store.StopLease(l.ID, "terminated_balance", "余额不足自动终止租约")
				continue
			}
			if totalSeller > 0 {
				_, _ = s.store.AdjustUserBalance(l.SellerID, totalSeller, "lease_earn", l.ID, l.NodeID, 0,
					fmt.Sprintf("共享节点 #%d 租约收益 (租约 #%d)", l.NodeID, l.ID), true)
			}
		}

		s.store.UpdateLeaseBilling(l.ID, secDelta, bytesDelta, totalBuyer, totalSeller, profit)
	}
}

// ConfirmRechargeOrder atomically marks an order paid and credits the user's wallet.
func (s *Service) ConfirmRechargeOrder(orderID int64, extTradeNo, remark string) (*store.RechargeOrder, error) {
	order, err := s.store.GetRechargeOrderByID(orderID)
	if err != nil || order == nil {
		return nil, errors.New("recharge order not found")
	}
	if order.Status == "paid" {
		return order, nil
	}
	if order.Status != "pending" {
		return nil, fmt.Errorf("cannot confirm order in status %q", order.Status)
	}
	if err := s.store.UpdateRechargeOrderStatus(order.ID, "paid", extTradeNo, remark, true); err != nil {
		return nil, err
	}
	_, err = s.store.AdjustUserBalance(order.UserID, order.AmountUnits, "recharge", 0, 0, 0,
		fmt.Sprintf("充值到账 %s (%s)", order.OrderNo, order.Channel), true)
	if err != nil {
		return nil, err
	}
	return s.store.GetRechargeOrderByID(order.ID)
}

// RefundRechargeOrder reverses a previously paid recharge order.
func (s *Service) RefundRechargeOrder(orderID int64, reason string) (*store.RechargeOrder, error) {
	order, err := s.store.GetRechargeOrderByID(orderID)
	if err != nil || order == nil {
		return nil, errors.New("recharge order not found")
	}
	if order.Status != "paid" {
		return nil, errors.New("only paid orders can be refunded")
	}
	if _, err := s.store.AdjustUserBalance(order.UserID, -order.AmountUnits, "refund", 0, 0, 0,
		fmt.Sprintf("充值订单退款冲正 %s: %s", order.OrderNo, reason), true); err != nil {
		return nil, err
	}
	_ = s.store.UpdateRechargeOrderStatus(order.ID, "refunded", order.ExternalTradeNo, reason, false)
	return s.store.GetRechargeOrderByID(order.ID)
}

// VerifyPaymentWebhookSignature validates HMAC-SHA256 signatures for external payment callbacks.
func (s *Service) VerifyPaymentWebhookSignature(payload []byte, sigHex string) bool {
	secret := strings.TrimSpace(s.store.GetSettingDefault("payment_webhook_secret", ""))
	if secret == "" || strings.TrimSpace(sigHex) == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(expected)), []byte(strings.ToLower(strings.TrimSpace(sigHex))))
}

// EvaluateAllUserLevels recalculates user levels based on total online hours and contributed traffic.
func (s *Service) EvaluateAllUserLevels() int {
	users, err := s.store.ListUsers()
	if err != nil {
		return 0
	}
	levels, err := s.store.ListUserLevels()
	if err != nil || len(levels) == 0 {
		return 0
	}
	updated := 0
	for _, u := range users {
		if u.LevelLocked {
			continue
		}
		hours := u.TotalOnlineSeconds / 3600
		gb := u.ContributedTraffic / (1024 * 1024 * 1024)
		target := levels[0]
		if strings.EqualFold(u.Role, "admin") {
			target = levels[len(levels)-1]
		} else {
			for _, lv := range levels {
				if hours >= int64(lv.MinOnlineHours) && gb >= int64(lv.MinContributedGB) {
					target = lv
				}
			}
		}
		score := int(hours*2 + gb*5)
		if target.ID != u.LevelID {
			s.store.UpdateUserLevelMetrics(u.ID, target.ID, 0, 0, score, fmt.Sprintf("自动评估升级至 %s", target.Name))
			updated++
		}
	}
	return updated
}
