package model

// Wire structs represent complete readings before status annotation.
// Nullable provider objects and numeric-or-string values retain explicit nulls.
type Provider struct {
	Provider   string `json:"provider"`
	Available  bool   `json:"available"`
	ObservedAt string `json:"observed_at"`
	Source     string `json:"source"`
}
type Window struct {
	Window           string `json:"window"`
	RemainingPercent any    `json:"remaining_percent"`
	UsedPercent      any    `json:"used_percent"`
	WindowMinutes    any    `json:"window_minutes"`
	ResetTime        any    `json:"reset_time"`
}
type Annotation struct {
	WaitingReset bool `json:"waiting_reset"`
	ErrorClass   any  `json:"error_class"`
	NeedsHuman   bool `json:"needs_human"`
	HumanAction  any  `json:"human_action"`
}
type ProviderStatus struct {
	Annotation
	WaitingResetBuckets any `json:"waiting_reset_buckets"`
}
type ProbeError struct {
	Provider              string   `json:"provider"`
	Available             bool     `json:"available"`
	ObservedAt            string   `json:"observed_at"`
	Error                 any      `json:"error"`
	Source                string   `json:"source,omitempty"`
	ErrorCode             any      `json:"error_code,omitempty"`
	KeychainLocked        any      `json:"keychain_locked,omitempty"`
	BrowserKeyUnavailable any      `json:"browser_key_unavailable,omitempty"`
	FailureDetail         any      `json:"failure_detail,omitempty"`
	AuthFailureStreak     any      `json:"auth_failure_streak,omitempty"`
	ProfileDiagnostics    []Object `json:"profile_diagnostics,omitempty"`
}
type Claude struct {
	Provider
	Plan                any      `json:"plan"`
	FiveHourLeft        any      `json:"5h_left"`
	SevenDayLeft        any      `json:"7d_left"`
	FiveHourReset       any      `json:"5h_reset"`
	SevenDayReset       any      `json:"7d_reset"`
	WeeklyModels        []Object `json:"weekly_models"`
	CloudSessionCredits Object   `json:"cloud_session_credits"`
	SevenDayLeftByModel Object   `json:"7d_left_by_model"`
	APICredit           Object   `json:"api_credit"`
}
type Codex struct {
	Provider
	AllowAppServer        bool     `json:"allow_app_server"`
	Plan                  any      `json:"plan"`
	LimitID               any      `json:"limit_id"`
	RateLimitReachedType  any      `json:"rate_limit_reached_type"`
	FiveHour              Object   `json:"five_hour"`
	Weekly                Object   `json:"weekly"`
	FiveHourLeft          any      `json:"5h_left"`
	SevenDayLeft          any      `json:"7d_left"`
	FiveHourReset         any      `json:"5h_reset"`
	SevenDayReset         any      `json:"7d_reset"`
	Groups                []Object `json:"groups"`
	Buckets               []Object `json:"buckets"`
	Primary               Object   `json:"primary"`
	Secondary             Object   `json:"secondary"`
	Credits               Object   `json:"credits"`
	NextExpiringTranche   any      `json:"next_expiring_tranche"`
	RateLimitResetCredits any      `json:"rate_limit_reset_credits"`
	GroupCount            int      `json:"group_count"`
	BucketCount           int      `json:"bucket_count"`
	FallbackReason        any      `json:"fallback_reason"`
	Cache                 Object   `json:"cache"`
}
type DeepSeek struct {
	Provider
	Balances any `json:"balances"`
}
type Venice struct {
	Provider
	Currency             any `json:"currency"`
	TotalUSD             any `json:"total_usd"`
	USD                  any `json:"usd"`
	BundledCredits       any `json:"bundled_credits"`
	EarnedCredits        any `json:"earned_credits"`
	Diem                 any `json:"diem"`
	DiemEpochAllocation  any `json:"diem_epoch_allocation"`
	DiemRemainingPercent any `json:"diem_remaining_percent"`
	ConsumptionCurrency  any `json:"consumption_currency"`
	APITier              any `json:"api_tier"`
}
type RunningHub struct {
	Provider
	Currency               any `json:"currency"`
	RemainMoney            any `json:"remain_money"`
	LegacyRemainCoins      any `json:"legacy_remain_coins"`
	PointsNextExpiry       any `json:"points_next_expiry"`
	PointsExpiringNext     any `json:"points_expiring_next"`
	PointsExpirySource     any `json:"points_expiry_source"`
	PointsExpiryObservedAt any `json:"points_expiry_observed_at"`
	PointBatches           any `json:"point_batches"`
	NextExpiringTranche    any `json:"next_expiring_tranche"`
	RemainPoints           any `json:"remain_points"`
	CurrentTaskCounts      any `json:"current_task_counts"`
	APIType                any `json:"api_type"`
}
type Cloudflare struct {
	Provider
	Currency any      `json:"currency"`
	TotalUSD any      `json:"total_usd"`
	Accounts []Object `json:"accounts"`
}
type Google struct {
	Provider
	Summary     Object   `json:"summary"`
	Primary     Object   `json:"primary"`
	Groups      []Object `json:"groups"`
	Buckets     []Object `json:"buckets"`
	Antigravity Object   `json:"antigravity"`
}
type Gemini struct {
	Provider
	SubscriptionStatus any      `json:"subscription_status"`
	Plan               any      `json:"plan"`
	SubscriptionSource any      `json:"subscription_source"`
	Cached             bool     `json:"cached"`
	CacheAgeSeconds    any      `json:"cache_age_seconds"`
	CacheStale         bool     `json:"cache_stale"`
	Summary            Object   `json:"summary"`
	Buckets            []Object `json:"buckets"`
	Models             []Object `json:"models"`
	UnavailableReason  any      `json:"unavailable_reason"`
}
type GoogleFlow struct {
	Provider
	BrowserProfile      any      `json:"browser_profile"`
	ProfileDiagnostics  []Object `json:"profile_diagnostics"`
	Plan                any      `json:"plan"`
	PaygateTier         any      `json:"paygate_tier"`
	CreditMode          any      `json:"credit_mode"`
	BalanceTotal        any      `json:"balance_total"`
	SubscriptionCredits any      `json:"subscription_credits"`
	TopUpCredits        any      `json:"top_up_credits"`
	MonthlyAllowance    any      `json:"monthly_allowance"`
	DailyRemaining      any      `json:"daily_remaining"`
	ResetAt             any      `json:"reset_at"`
	ResetTime           any      `json:"reset_time"`
	NextExpiringTranche any      `json:"next_expiring_tranche"`
}
type LLMAPI struct {
	Provider
	Balances any `json:"balances"`
}
type Copilot struct {
	Provider
	SubscriptionStatus any      `json:"subscription_status"`
	SubscriptionSource any      `json:"subscription_source"`
	AccessTypeSKU      any      `json:"access_type_sku"`
	Plan               any      `json:"plan"`
	PlanLabel          any      `json:"plan_label"`
	Unit               any      `json:"unit"`
	Window             string   `json:"window"`
	RemainingPercent   any      `json:"remaining_percent"`
	Remaining          any      `json:"remaining"`
	Entitlement        any      `json:"entitlement"`
	Used               any      `json:"used"`
	OveragePermitted   any      `json:"overage_permitted"`
	OverageCount       any      `json:"overage_count"`
	ResetTime          any      `json:"reset_time"`
	Summary            Object   `json:"summary"`
	Buckets            []Object `json:"buckets"`
}
type Grok struct {
	Provider
	Window           string   `json:"window"`
	RemainingPercent any      `json:"remaining_percent"`
	UsedPercent      any      `json:"used_percent"`
	ResetTime        any      `json:"reset_time"`
	Summary          Object   `json:"summary"`
	Products         []Object `json:"products"`
	PageSnapshot     bool     `json:"page_snapshot,omitempty"`
}
type CreditRecord struct {
	Contract             string   `json:"contract"`
	Provider             string   `json:"provider"`
	Status               string   `json:"status"`
	AccountIdentity      Object   `json:"account_identity"`
	OrganizationIdentity Object   `json:"organization_identity"`
	BindingStatus        string   `json:"binding_status"`
	Currency             any      `json:"currency"`
	PromotionalBalance   any      `json:"promotional_balance"`
	PurchasedBalance     any      `json:"purchased_balance"`
	Total                any      `json:"total"`
	Grants               []Object `json:"grants"`
	PurchasedGrants      any      `json:"purchased_grants"`
	ObservedAt           any      `json:"observed_at"`
	CheckedAt            string   `json:"checked_at"`
	SourceUpdatedAt      any      `json:"source_updated_at"`
	Source               string   `json:"source"`
	ErrorCode            any      `json:"error_code"`
	RefreshErrorCode     any      `json:"refresh_error_code"`
	NextGrantAt          any      `json:"next_grant_at"`
	UsageRestrictions    any      `json:"usage_restrictions"`
	BillingURL           string   `json:"billing_url"`
}
