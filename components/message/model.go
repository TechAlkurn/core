package message

// The columns this package writes. They are not registered with activerecord:
// the app's own models of the same tables stay the ones it reads with.

const statusOpen = "Open"

// Message is one row of user_message. A conversation is all rows with the same
// MessageId; CreatedAt (milliseconds) tells its messages apart.
type Message struct {
	MessageId      uint32  `gorm:"primaryKey;autoIncrement:false" json:"message_id"`
	Identifier     string  `json:"identifier"`
	SenderId       uint32  `json:"sender_id"`
	Text           *string `json:"text"`
	Status         string  `json:"status"`
	NotificationId *uint32 `json:"notification_id"`
	IsSystem       *uint8  `json:"is_system"`
	IsUpdated      *uint8  `json:"is_updated"`
	CreatedAt      uint64  `gorm:"primaryKey;autoIncrement:false;autoCreateTime:false" json:"created_at"`
}

func (Message) TableName() string { return "user_message" }

// thread hands out the conversation ids.
type thread struct {
	MessageId     uint32 `gorm:"primaryKey;autoIncrement"`
	Identifier    string
	CreatedAt     uint64 `gorm:"autoCreateTime:false"`
	LastMessageAt uint64
}

func (thread) TableName() string { return "user_message_thread" }

type recipient struct {
	MessageId   uint32 `gorm:"primaryKey;autoIncrement:false"`
	CreatedAt   uint64 `gorm:"primaryKey;autoIncrement:false;autoCreateTime:false"`
	RecipientId uint32 `gorm:"primaryKey;autoIncrement:false"`
	Status      string
}

func (recipient) TableName() string { return "user_message_recipients" }

type attachment struct {
	AttachmentId uint32 `gorm:"primaryKey;autoIncrement:false"`
	MessageId    uint32 `gorm:"primaryKey;autoIncrement:false"`
	CreatedAt    uint64 `gorm:"primaryKey;autoIncrement:false;autoCreateTime:false"`
	SenderId     uint32
}

func (attachment) TableName() string { return "user_message_attachments" }

type module struct {
	MessageId uint32 `gorm:"primaryKey;autoIncrement:false"`
	CreatedAt uint64 `gorm:"primaryKey;autoIncrement:false;autoCreateTime:false"`
	ItemId    *uint32
	Module    *string
	UpdatedAt uint64 `gorm:"autoUpdateTime"`
}

func (module) TableName() string { return "user_message_module" }

type item struct {
	MessageId uint32 `gorm:"primaryKey;autoIncrement:false"`
	ItemId    uint32
	Module    string
	CreatedAt uint32 `gorm:"autoCreateTime"`
	UpdatedAt uint32 `gorm:"autoUpdateTime"`
}

func (item) TableName() string { return "user_message_item" }

type info struct {
	MessageId uint32 `gorm:"primaryKey;autoIncrement:false"`
	SenderId  uint32
	Subject   string
	Status    string
	CreatedAt uint32 `gorm:"autoCreateTime"`
	UpdatedAt uint32 `gorm:"autoUpdateTime"`
}

func (info) TableName() string { return "user_message_info" }

type group struct {
	MessageId uint32 `gorm:"primaryKey;autoIncrement:false"`
	UserId    uint32
	Title     string
	ImageId   *uint32
	CreatedAt uint32 `gorm:"autoCreateTime"`
	UpdatedAt uint32 `gorm:"autoUpdateTime"`
}

func (group) TableName() string { return "user_message_group" }

type groupRecipient struct {
	MessageId   uint32 `gorm:"primaryKey;autoIncrement:false"`
	RecipientId uint32 `gorm:"primaryKey;autoIncrement:false"`
	Status      int8
}

func (groupRecipient) TableName() string { return "user_message_group_recipients" }
