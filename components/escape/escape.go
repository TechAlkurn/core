package components

import (
	"crypto/md5"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"app/pkg/application/common/helpers"
	"app/pkg/application/common/model"
	"app/pkg/config"
	"app/pkg/core/reqctx"

	"github.com/TechAlkurn/core/lib"
	"golang.org/x/text/unicode/norm"
)

type escape struct{}

type Escape interface {
	CreateLinks(content string) string
	StrEscape(content string) string
	GetHashtag(tag string, update bool) *model.CoreHashtags
	CreateHashtags(content string) string
	GetText(content string) string
	CreateMentions(content string) map[string]any
	FindVariables(content string) any
	GetEmoticons(content string) string
	GetLinks(content string) string
	LinkPreview(content string) string
	Utf8Encode(content string) string
	Utf8Decode(content string) string
	GetHashtags(content string) string
	FilterWords(content string) string
	AbusedWords(str string) bool
	FilterContent(content string) string
}

func NewEscape() Escape {
	return &escape{}
}

func (c *escape) CreateLinks(content string) string {
	return ""
}

func (c *escape) StrEscape(content string) string {
	censored_words := []string{
		config.GetString("censored_words"),
		config.GetString("global_abused_words"),
	}
	content = strings.TrimSpace(content)
	content = strings.Replace(content, "&amp;", "&", -1)
	keywords := strings.SplitSeq(strings.Join(censored_words, ","), ",")
	for keyword := range keywords {
		content = strings.Replace(content, keyword, "", -1)
	}
	return content
}

func (c *escape) GetHashtag(tag string, update bool) *model.CoreHashtags {
	tag = c.StrEscape(tag)
	if lib.IsEmpty(tag) {
		return nil
	}
	modelHash := helpers.NewCoreHashtags(&model.CoreHashtags{}).FindItem(" tag = ? ", tag)
	if !lib.IsNil(modelHash) {
		modelHash.TrendUseNum = modelHash.TrendUseNum + 1
		if update {
			modelHash.LastTrendTime = int32(time.Now().Unix())
		}
		modelHash.SaveDB(modelHash)
	} else {
		modelHash := (&model.CoreHashtags{})
		hash := md5.Sum([]byte(tag))
		params := map[string]any{
			"hash":            hex.EncodeToString(hash[:]),
			"tag":             tag,
			"last_trend_time": int32(time.Now().Unix()),
			"trend_use_num":   1,
		}
		modelHash.SaveDB(params)
	}
	return modelHash
}

func (c *escape) CreateHashtags(content string) string {
	rgx := regexp.MustCompile(`/#([^[:space:][:punct:]]+)/`)
	for _, matches := range rgx.FindAllStringSubmatch(content, -1) {
		for _, tag := range matches {
			if hash := c.GetHashtag(tag, true); hash != nil {
				search := "#" + tag
				replace := "#[" + tag + "]"
				content = strings.Replace(content, search, replace, -1)
			}
		}
	}
	return content
}

func (c *escape) GetText(content string) string {
	return ""
}

func (c *escape) CreateMentions(content string) map[string]any {
	return nil
}

func (c *escape) FindVariables(content string) any {
	return nil
}

func (c *escape) GetEmoticons(content string) string {
	return ""
}

func (c *escape) GetLinks(content string) string {
	return ""
}

func (c *escape) LinkPreview(content string) string {
	return ""
}

func (c *escape) Utf8Encode(content string) string {
	return norm.NFC.String(content)
}

func (c *escape) Utf8Decode(content string) string {
	return ""
}

func (c *escape) GetHashtags(content string) string {
	return ""
}

func (c *escape) FilterWords(content string) string {
	loginId := reqctx.UserID()
	words := strings.SplitSeq(config.GetString("global_abused_words"), ",")
	for word := range words {
		content = strings.Replace(content, word, "*****", -1)
	}
	if lib.IsEmpty(loginId) {
		user, _ := (&model.UserProfile{}).FindOne("user_id = ?", loginId)
		if !lib.IsNil(user) {
			words := strings.SplitSeq(*user.AbusedWords, ",")
			for word := range words {
				content = strings.Replace(content, word, "*****", -1)
			}
		}
	}
	return content
}

func (c *escape) AbusedWords(str string) bool {
	words := strings.SplitSeq(config.GetString("global_abused_words"), ",")
	for word := range words {
		if strings.Contains(str, word) {
			return true
		}
	}
	return false
}

func (c *escape) FilterContent(content string) string {
	content = c.CreateHashtags(content)
	content = c.FilterWords(content)
	// content = c.Utf8Encode(content)
	return content
}
