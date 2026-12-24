package notification

// The columns this package reads and writes. They are not registered with
// activerecord: the app's own models of the same tables stay the ones it reads
// with, and the app's save hooks do not run for these rows.

// Action is one row of core_notification_action: what to do for one key.
type Action struct {
	Id             uint32  `gorm:"primaryKey"`
	Name           string  `gorm:"column:name"`
	Action         string  `gorm:"column:action"`
	SenderUrl      *string `gorm:"column:sender_url"`
	ReceiverUrl    *string `gorm:"column:receiver_url"`
	ReceiverFormat *string `gorm:"column:receiver_format"`
	MessageFormat  *string `gorm:"column:message_format"`
	IsAdmin        *int8   `gorm:"column:is_admin"`
	IsMail         *int8   `gorm:"column:is_mail"`
	IsSetting      *int8   `gorm:"column:is_setting"`
	IsFcm          *int8   `gorm:"column:is_fcm"`
	IsTrigger      *int8   `gorm:"column:is_trigger"`
	IsMessage      *int8   `gorm:"column:is_message"`
	IsSms          *int8   `gorm:"column:is_sms"`
	IsReceiver     *int8   `gorm:"column:is_receiver"`
	Status         *int8   `gorm:"column:status"`
}

func (Action) TableName() string { return "core_notification_action" }

func flag(v *int8) int8 {
	if v == nil {
		return 0
	}
	return *v
}

func str(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// Notification is one saved core_notification row. Id is the row's key, whose
// column is `id` in most apps and `message_id` in older ones.
type Notification struct {
	Id       uint32
	ActionId uint32
	ItemId   uint32
	Module   string
	SenderId uint32
	Text     string
}

// notificationRow and legacyNotificationRow write core_notification; only the
// name of the key column differs. The columns are a named embedded field:
// GORM skips an anonymous field of an unexported type, which made every
// insert `INSERT INTO core_notification VALUES()`.
type notificationColumns struct {
	ActionId  uint32 `gorm:"column:action_id"`
	ItemId    uint32 `gorm:"column:item_id"`
	Module    string `gorm:"column:module"`
	SenderId  uint32 `gorm:"column:sender_id"`
	Text      string `gorm:"column:text"`
	CreatedAt uint32 `gorm:"column:created_at;autoCreateTime"`
}

type notificationRow struct {
	Id   uint32              `gorm:"column:id;primaryKey;autoIncrement"`
	Cols notificationColumns `gorm:"embedded"`
}

func (notificationRow) TableName() string { return "core_notification" }

type legacyNotificationRow struct {
	Id   uint32              `gorm:"column:message_id;primaryKey;autoIncrement"`
	Cols notificationColumns `gorm:"embedded"`
}

func (legacyNotificationRow) TableName() string { return "core_notification" }

type recipientRow struct {
	MessageId   uint32 `gorm:"column:message_id;primaryKey;autoIncrement:false"`
	RecipientId uint32 `gorm:"column:recipient_id;primaryKey;autoIncrement:false"`
	Status      string `gorm:"column:status"`
}

func (recipientRow) TableName() string { return "core_notification_recipients" }
