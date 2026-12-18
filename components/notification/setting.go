package notification

import (
	"github.com/TechAlkurn/core/cons"
	"github.com/TechAlkurn/core/db/activerecord"
)

// Who an action goes to (core_notification_action.is_receiver).
const (
	receiverAll      = 0 // everyone (also NULL)
	receiverSender   = 1 // only the sender
	receiverOthers   = 2 // everyone but the sender
	settingEnabled   = "Enabled"
	settingYes       = "Yes"
	stopNotification = "stop_notification"
)

// setting returns the user's user_setting value for key ("" when none).
func setting(userId uint32, key string) (string, bool) {
	var values []string
	activerecord.DB().Table("user_setting").
		Where("user_id = ? AND `key` = ?", userId, key).
		Limit(1).Pluck("value", &values)
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// optedIn reports whether the user turned the action on, for actions that
// users switch on themselves (is_setting = user). A user without the setting
// has not opted in.
func optedIn(action *Action, userId uint32) bool {
	if flag(action.IsSetting) != cons.CORE_NOTIFICATION_ACTION_IS_SETTING_USER {
		return true
	}
	v, ok := setting(userId, action.Action)
	return ok && (v == settingEnabled || v == settingYes)
}

// settingAllows reports whether the sender's settings let the action run.
func (s *Service) settingAllows(action *Action, senderId uint32) bool {
	return optedIn(action, senderId)
}

// receiverAllows reports whether userId gets the action: it must be enabled,
// is_receiver must include the user, and the user must have opted in.
func (s *Service) receiverAllows(action *Action, userId, senderId uint32) bool {
	if flag(action.Status) != cons.CORE_NOTIFICATION_ACTION_STATUS_YES {
		return false
	}
	switch flag(action.IsReceiver) {
	case receiverAll:
	case receiverSender:
		if userId != senderId {
			return false
		}
	case receiverOthers:
		if userId == senderId {
			return false
		}
	default:
		return false
	}
	return optedIn(action, userId)
}

// stopped reports whether the user turned off all notifications
// (user_setting stop_notification = Yes).
func stopped(userId uint32) bool {
	v, _ := setting(userId, stopNotification)
	return v == settingYes
}
