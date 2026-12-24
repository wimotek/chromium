package store

import (
	"fmt"
	"math"
	"strconv"

	"github.com/wimotek/hubcore/pkg/chromiumsync"
	"github.com/wimotek/hubcore/pkg/oidcauth"
)

// UnitsPerYuan represents 1.0000 CNY = 10000 units (zero floating-point drift).
const UnitsPerYuan int64 = 10000

// UnitsToYuan converts integer units to float yuan rounded to 4 decimals.
func UnitsToYuan(units int64) float64 {
	return math.Round(float64(units)) / float64(UnitsPerYuan)
}

// UnitsToYuanStr formats integer units as "0.00" or "0.0000" when fractional cents exist.
func UnitsToYuanStr(units int64) string {
	y := float64(units) / float64(UnitsPerYuan)
	if units%100 != 0 {
		return fmt.Sprintf("%.4f", y)
	}
	return fmt.Sprintf("%.2f", y)
}

// YuanToUnits converts float yuan to integer units.
func YuanToUnits(y float64) int64 {
	return int64(math.Round(y * float64(UnitsPerYuan)))
}

// ParseYuanAny parses numeric or string yuan values into integer units.
func ParseYuanAny(v any) int64 {
	switch t := v.(type) {
	case float64:
		return YuanToUnits(t)
	case int64:
		return t * UnitsPerYuan
	case int:
		return int64(t) * UnitsPerYuan
	case string:
		if f, err := strconv.ParseFloat(t, 64); err == nil {
			return YuanToUnits(f)
		}
	}
	return 0
}

type Plan struct {
	ID                     int64   `json:"id"`
	Code                   string  `json:"code"`
	Name                   string  `json:"name"`
	MonthlyPriceUnits      int64   `json:"monthly_price_units"`
	MonthlyPriceYuan       float64 `json:"monthly_price_yuan"`
	MaxNodes               int     `json:"max_nodes"`
	MaxActiveLeases        int     `json:"max_active_leases"`
	MaxMonthlyTrafficBytes int64   `json:"max_monthly_traffic_bytes"`
	PlatformFeeDiscountBps int     `json:"platform_fee_discount_bps"`
	CanShareNodes          bool    `json:"can_share_nodes"`
	IsDefault              bool    `json:"is_default"`
	Description            string  `json:"description"`
}

type UserLevel struct {
	ID               int64  `json:"id"`
	Code             string `json:"code"`
	Name             string `json:"name"`
	RankOrder        int    `json:"rank_order"`
	BadgeColor       string `json:"badge_color"`
	MinOnlineHours   int    `json:"min_online_hours"`
	MinContributedGB int    `json:"min_contributed_gb"`
	MaxAvgLatencyMs  int    `json:"max_avg_latency_ms"`
	MinSpeedKbps     int    `json:"min_speed_kbps"`
	ReverseFeeBps    int    `json:"reverse_fee_bps"`
	PublicWSSFeeBps  int    `json:"public_wss_fee_bps"`
	BuyerDiscountBps int    `json:"buyer_discount_bps"`
	Description      string `json:"description"`
}

type User struct {
	ID                     int64  `json:"id"`
	Username               string `json:"username"`
	Email                  string `json:"email"`
	EmailVerified          bool   `json:"email_verified"`
	PasswordHash           string `json:"-"`
	Role                   string `json:"role"`
	Status                 string `json:"status"`
	PlanID                 int64  `json:"plan_id"`
	InviteCode             string `json:"invite_code"`
	InvitedByID            int64  `json:"invited_by_id,omitempty"`
	LevelID                int64  `json:"level_id"`
	LevelLocked            bool   `json:"level_locked"`
	TotalOnlineSeconds     int64  `json:"total_online_seconds"`
	AvgNodeLatencyMs       int    `json:"avg_node_latency_ms"`
	AvgNodeSpeedKbps       int    `json:"avg_node_speed_kbps"`
	ContributedTraffic     int64  `json:"contributed_traffic_bytes"`
	LevelScore             int    `json:"level_score"`
	LevelEvaluatedAt       string `json:"level_evaluated_at"`
	LastLevelChangeReason  string `json:"last_level_change_reason"`
	BalanceUnits           int64  `json:"balance_units"`
	BalanceYuan            string `json:"balance_yuan"`
	FrozenUnits            int64  `json:"frozen_units"`
	TotalRechargedUnits    int64  `json:"total_recharged_units"`
	TotalRechargedYuan     string `json:"total_recharged_yuan"`
	TotalSpentUnits        int64  `json:"total_spent_units"`
	TotalSpentYuan         string `json:"total_spent_yuan"`
	TotalEarnedUnits       int64  `json:"total_earned_units"`
	TotalEarnedYuan        string `json:"total_earned_yuan"`
	MonthlyTrafficBytes    int64  `json:"monthly_traffic_bytes"`
	SelfReverseBilledBytes int64  `json:"self_reverse_billed_bytes"`
	SelfReverseBilledUnits int64  `json:"self_reverse_billed_units"`
	SelfReverseBilledYuan  string `json:"self_reverse_billed_yuan"`
	LastCheckinDate        string `json:"last_checkin_date"`
	CheckinStreak          int    `json:"checkin_streak"`
	LastMonthlyClaimYM     string `json:"last_monthly_claim_ym"`
	APIKey                 string `json:"api_key,omitempty"`
	ClusterJoinToken       string `json:"cluster_join_token,omitempty"`
	CreatedAt              string                    `json:"created_at"`
	LastLoginAt            string                    `json:"last_login_at"`
	HasLocalPassword       bool                      `json:"has_local_password"`
	OAuthIdentities        []oidcauth.IdentityRecord `json:"oauth_identities,omitempty"`
}

// FillComputed populates human-readable yuan strings and optionally strips secrets.
func (u *User) FillComputed(includeSecrets bool) User {
	cp := *u
	cp.BalanceYuan = UnitsToYuanStr(cp.BalanceUnits)
	cp.TotalRechargedYuan = UnitsToYuanStr(cp.TotalRechargedUnits)
	cp.TotalSpentYuan = UnitsToYuanStr(cp.TotalSpentUnits)
	cp.TotalEarnedYuan = UnitsToYuanStr(cp.TotalEarnedUnits)
	cp.SelfReverseBilledYuan = UnitsToYuanStr(cp.SelfReverseBilledUnits)
	cp.HasLocalPassword = cp.PasswordHash != ""
	if !includeSecrets {
		cp.APIKey = ""
		cp.ClusterJoinToken = ""
	}
	return cp
}

type ReferralReward struct {
	ID                int64  `json:"id"`
	InviterID         int64  `json:"inviter_id"`
	InviteeID         int64  `json:"invitee_id"`
	InviteeUsername   string `json:"invitee_username"`
	InviterBonusUnits int64  `json:"inviter_bonus_units"`
	InviterBonusYuan  string `json:"inviter_bonus_yuan"`
	InviteeBonusUnits int64  `json:"invitee_bonus_units"`
	InviteeBonusYuan  string `json:"invitee_bonus_yuan"`
	Status            string `json:"status"`
	Remark            string `json:"remark"`
	CreatedAt         string `json:"created_at"`
}

type Announcement struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	Content        string `json:"content"`
	Level          string `json:"level"`
	IsPinned       bool   `json:"is_pinned"`
	IsActive       bool   `json:"is_active"`
	ShowOnAuth     bool   `json:"show_on_auth"`
	AuthorUsername string `json:"author_username"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type Node struct {
	ID                     int64  `json:"id"`
	OwnerID                int64  `json:"owner_id"`
	Name                   string `json:"name"`
	GroupName              string `json:"group_name"`
	Enabled                int    `json:"enabled"`
	ConnType               string `json:"conn_type"`
	NodeUUID               string `json:"node_uuid"`
	Fingerprint            string `json:"fingerprint"`
	IsSource               int    `json:"is_source"`
	RemoteCDPPort          int    `json:"remote_cdp_port"`
	LocalBindPort          int    `json:"local_bind_port"`
	CookieCount            int    `json:"cookie_count"`
	AutoTunnel             int    `json:"auto_tunnel"`
	Status                 string `json:"status"`
	LastSync               string `json:"last_sync"`
	NetworkMode            string `json:"network_mode"`
	RecommendedEndpoint    string `json:"recommended_endpoint"`
	WSSEndpoint            string `json:"wss_endpoint"`
	EdgeWSSSecret          string `json:"edge_wss_secret,omitempty"`
	LastIP                 string `json:"last_ip"`
	IPv4Reachable          int    `json:"ipv4_reachable"`
	IPv6Reachable          int    `json:"ipv6_reachable"`
	ClientType             string `json:"client_type"`
	APIEnabled             int    `json:"api_enabled"`
	CDPRxBytes             int64  `json:"cdp_rx_bytes"`
	CDPTxBytes             int64  `json:"cdp_tx_bytes"`
	NetRxBytes             int64  `json:"net_rx_bytes"`
	NetTxBytes             int64  `json:"net_tx_bytes"`
	ActiveCDPStreams       int    `json:"active_cdp_streams"`
	LastMetricsAt          string `json:"last_metrics_at"`
	AvgLatencyMs           int    `json:"avg_latency_ms"`
	AvgSpeedKbps           int    `json:"avg_speed_kbps"`
	OnlineSeconds          int64  `json:"online_seconds"`
	LastOnlineTickAt       string `json:"last_online_tick_at"`
	ShareEnabled           int    `json:"share_enabled"`
	ShareTitle             string `json:"share_title"`
	ShareRegion            string `json:"share_region"`
	ShareTags              string `json:"share_tags"`
	SellerPricePerHour     int64  `json:"seller_price_per_hour_units"`
	SellerPricePerGB       int64  `json:"seller_price_per_gb_units"`
	MaxConcurrentLeases    int    `json:"max_concurrent_leases"`
	ActiveLeaseCount       int    `json:"active_lease_count"`
	IsolationMode          string `json:"isolation_mode"`
	TotalLeasedSeconds     int64  `json:"total_leased_seconds"`
	TotalLeasedBytes       int64  `json:"total_leased_bytes"`
	CreatedAt              string `json:"created_at"`
	TunnelActive           bool   `json:"tunnel_active"`
	QualityGrade           string `json:"quality_grade,omitempty"`
}

func (n *Node) ToDescriptor() chromiumsync.NodeDescriptor {
	return chromiumsync.NodeDescriptor{
		ID:              n.ID,
		ConnType:        n.ConnType,
		RemoteCDPPort:   n.RemoteCDPPort,
		LocalBindPort:   n.LocalBindPort,
		NetworkMode:     n.NetworkMode,
		RecommendedAddr: n.RecommendedEndpoint,
	}
}

type NodeLease struct {
	ID                  int64  `json:"id"`
	NodeID              int64  `json:"node_id"`
	SellerID            int64  `json:"seller_id"`
	BuyerID             int64  `json:"buyer_id"`
	Status              string `json:"status"`
	LeaseToken          string `json:"-"`
	IsolationProfileID  string `json:"isolation_profile_id"`
	ChannelType         string `json:"channel_type"`
	SellerLevelCode     string `json:"seller_level_code"`
	SellerHourUnits     int64  `json:"seller_hour_units"`
	BuyerHourUnits      int64  `json:"buyer_hour_units"`
	SellerHourYuan      string `json:"seller_hour_yuan"`
	BuyerHourYuan       string `json:"buyer_hour_yuan"`
	SellerGBUnits       int64  `json:"seller_gb_units"`
	BuyerGBUnits        int64  `json:"buyer_gb_units"`
	SellerGBYuan        string `json:"seller_gb_yuan"`
	BuyerGBYuan         string `json:"buyer_gb_yuan"`
	PlatformFeeBps      int    `json:"platform_fee_bps"`
	ConsumedBytes       int64  `json:"consumed_bytes"`
	BilledBytes         int64  `json:"billed_bytes"`
	BilledSeconds       int64  `json:"billed_seconds"`
	BuyerSpentUnits     int64  `json:"buyer_spent_units"`
	BuyerSpentYuan      string `json:"buyer_spent_yuan"`
	SellerEarnedUnits   int64  `json:"seller_earned_units"`
	SellerEarnedYuan    string `json:"seller_earned_yuan"`
	PlatformProfitUnits int64  `json:"platform_profit_units"`
	PlatformProfitYuan  string `json:"platform_profit_yuan"`
	StartedAt           string `json:"started_at"`
	LastBilledAt        string `json:"last_billed_at"`
	EndedAt             string `json:"ended_at"`
	EndReason           string `json:"end_reason"`
	NodeName            string `json:"node_name,omitempty"`
	NodeRegion          string `json:"node_region,omitempty"`
}

func (l *NodeLease) FillYuan() {
	l.SellerHourYuan = UnitsToYuanStr(l.SellerHourUnits)
	l.BuyerHourYuan = UnitsToYuanStr(l.BuyerHourUnits)
	l.SellerGBYuan = UnitsToYuanStr(l.SellerGBUnits)
	l.BuyerGBYuan = UnitsToYuanStr(l.BuyerGBUnits)
	l.BuyerSpentYuan = UnitsToYuanStr(l.BuyerSpentUnits)
	l.SellerEarnedYuan = UnitsToYuanStr(l.SellerEarnedUnits)
	l.PlatformProfitYuan = UnitsToYuanStr(l.PlatformProfitUnits)
}

type BillingLedger struct {
	ID                  int64  `json:"id"`
	UserID              int64  `json:"user_id"`
	RelatedLeaseID      int64  `json:"related_lease_id,omitempty"`
	RelatedNodeID       int64  `json:"related_node_id,omitempty"`
	TxType              string `json:"tx_type"`
	AmountUnits         int64  `json:"amount_units"`
	AmountYuan          string `json:"amount_yuan"`
	BalanceAfterUnits   int64  `json:"balance_after_units"`
	BalanceAfterYuan    string `json:"balance_after_yuan"`
	PlatformSpreadUnits int64  `json:"platform_spread_units"`
	PlatformSpreadYuan  string `json:"platform_spread_yuan"`
	Remark              string `json:"remark"`
	CreatedAt           string `json:"created_at"`
}

type SyncPolicy struct {
	ID              int64  `json:"id"`
	OwnerID         int64  `json:"owner_id"`
	Name            string `json:"name"`
	Enabled         int    `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	SyncType        string `json:"sync_type"`
	SourceType      string `json:"source_type"`
	SourceID        int64  `json:"source_id"`
	SourceGroup     string `json:"source_group"`
	TargetType      string `json:"target_type"`
	TargetIDs       string `json:"target_ids"`
	TargetGroup     string `json:"target_group"`
	CreatedAt       string `json:"created_at"`
	LastRun         string `json:"last_run"`
}

type SyncLog struct {
	ID          int64  `json:"id"`
	OwnerID     int64  `json:"owner_id"`
	Timestamp   string `json:"timestamp"`
	SourceNode  string `json:"source_node"`
	TargetNodes string `json:"target_nodes"`
	CookieCount int    `json:"cookie_count"`
	Duration    string `json:"duration"`
	Status      string `json:"status"`
	Details     string `json:"details"`
}

type RechargeOrder struct {
	ID              int64  `json:"id"`
	OrderNo         string `json:"order_no"`
	UserID          int64  `json:"user_id"`
	Username        string `json:"username,omitempty"`
	Channel         string `json:"channel"`
	AmountUnits     int64  `json:"amount_units"`
	AmountYuan      string `json:"amount_yuan"`
	Status          string `json:"status"`
	PayURL          string `json:"pay_url"`
	QRCodeText      string `json:"qr_code_text"`
	ExternalTradeNo string `json:"external_trade_no"`
	CreatedAt       string `json:"created_at"`
	PaidAt          string `json:"paid_at"`
	Remark          string `json:"remark"`
}

type TrafficStat struct {
	ID           int64  `json:"id"`
	OwnerID      int64  `json:"owner_id"`
	NodeID       int64  `json:"node_id"`
	LeaseID      int64  `json:"lease_id"`
	BucketHour   string `json:"bucket_hour"`
	ChannelType  string `json:"channel_type"`
	RxBytes      int64  `json:"rx_bytes"`
	TxBytes      int64  `json:"tx_bytes"`
	RequestCount int64  `json:"request_count"`
	DurationSec  int64  `json:"duration_sec"`
}

type AuditLog struct {
	ID            int64  `json:"id"`
	ActorID       int64  `json:"actor_id,omitempty"`
	ActorUsername string `json:"actor_username"`
	Action        string `json:"action"`
	TargetType    string `json:"target_type"`
	TargetID      string `json:"target_id"`
	IP            string `json:"ip"`
	Status        string `json:"status"`
	DetailJSON    string `json:"detail_json"`
	CreatedAt     string `json:"created_at"`
}
