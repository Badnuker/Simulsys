// Package answerfiles is the attachment policy contract shared by the Panel and Judge Node.
package answerfiles

import (
	"math"
	"regexp"
	"strings"
)

const MB = 1 << 20

type Rules struct {
	AnswerMode        string   `json:"answer_mode"`
	MixedRequirement  string   `json:"mixed_requirement"`
	MaxAttachments    *float64 `json:"max_attachments"`
	MaxAttachmentMB   *float64 `json:"max_attachment_mb"`
	MaxTotalMB        *float64 `json:"max_total_mb"`
	AllowedExtensions []string `json:"allowed_extensions"`
}

type Limits struct {
	Count      int   `json:"count"`
	FileBytes  int64 `json:"file_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

var extension = regexp.MustCompile(`^\.[a-zA-Z0-9][a-zA-Z0-9_+-]*(\.[a-zA-Z0-9][a-zA-Z0-9_+-]*)*$`)

func (r Rules) Effective(platform Limits) Limits {
	if r.AnswerMode == "online" {
		return Limits{}
	}
	if r.MaxAttachments != nil {
		platform.Count = min(platform.Count, int(*r.MaxAttachments))
	}
	if r.MaxAttachmentMB != nil {
		platform.FileBytes = min(platform.FileBytes, int64(*r.MaxAttachmentMB)*MB)
	}
	if r.MaxTotalMB != nil {
		platform.TotalBytes = min(platform.TotalBytes, int64(*r.MaxTotalMB)*MB)
	}
	platform.FileBytes = min(platform.FileBytes, platform.TotalBytes)
	return platform
}

// RequirementIssue checks presence, not word counts or the quality of either answer.
func (r Rules) RequirementIssue(online, attached bool) string {
	if r.AnswerMode == "file" {
		online = false
	}
	if r.AnswerMode == "online" {
		attached = false
	}
	switch {
	case !online && !attached:
		return "No answer was provided."
	case !online && (r.MixedRequirement == "online" || r.MixedRequirement == "both") && r.AnswerMode == "mixed":
		return "An online answer is required."
	case !attached && (r.MixedRequirement == "file" || r.MixedRequirement == "both") && r.AnswerMode == "mixed":
		return "An attachment is required."
	}
	return ""
}

func (r Rules) Allows(name string) bool {
	if r.AnswerMode == "online" || name == "" || name != strings.TrimSpace(name) || strings.ContainsAny(name, "/\\\r\n\x00") || name == "." || name == ".." {
		return false
	}
	if len(r.AllowedExtensions) == 0 {
		return true
	}
	for _, ext := range r.AllowedExtensions {
		if len(name) > len(ext) && strings.EqualFold(name[len(name)-len(ext):], ext) {
			return true
		}
	}
	return false
}

// InvalidField identifies the first active constraint that cannot be published.
// Judge Nodes validate the problem independently of current deployment quotas.
func (r Rules) InvalidField(platform *Limits) string {
	switch r.AnswerMode {
	case "online":
		return ""
	case "file":
	case "mixed":
		switch r.MixedRequirement {
		case "", "either", "online", "file", "both":
		default:
			return "/mixed_requirement"
		}
	default:
		return "/answer_mode"
	}
	for _, p := range []struct {
		field string
		value *float64
	}{
		{"/max_attachments", r.MaxAttachments}, {"/max_attachment_mb", r.MaxAttachmentMB}, {"/max_total_mb", r.MaxTotalMB},
	} {
		if p.value != nil && (*p.value <= 0 || math.Trunc(*p.value) != *p.value) {
			return p.field
		}
	}
	for _, ext := range r.AllowedExtensions {
		if !extension.MatchString(ext) {
			return "/allowed_extensions"
		}
	}
	if platform != nil {
		if r.MaxAttachments != nil && *r.MaxAttachments > float64(platform.Count) {
			return "/max_attachments"
		}
		if r.MaxAttachmentMB != nil && *r.MaxAttachmentMB > float64(platform.FileBytes)/MB {
			return "/max_attachment_mb"
		}
		if r.MaxTotalMB != nil && *r.MaxTotalMB > float64(platform.TotalBytes)/MB {
			return "/max_total_mb"
		}
	}
	return ""
}
