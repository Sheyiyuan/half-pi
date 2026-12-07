package protocol

import "fmt"

const (
	// FaceFeatureWorkControl 协商工作单分页、人工接管和交还。
	FaceFeatureWorkControl FaceFeature = "work_control.v1"
	// FaceFeatureWorkCancel 协商工作单永久取消及相应状态投影。
	FaceFeatureWorkCancel FaceFeature = "work_cancel.v1"
	// TypeFaceWorkTakeover 请求持久接管当前工作单。
	TypeFaceWorkTakeover = "face.work.takeover"
	// TypeFaceWorkResume 请求把已暂停的工作单交还给 Worker。
	TypeFaceWorkResume = "face.work.resume"
	// TypeFaceWorkCancel 请求永久取消工作单。
	TypeFaceWorkCancel = "face.work.cancel"
	// TypeFaceWorkList 读取当前会话的工作单摘要页。
	TypeFaceWorkList = "face.work.list"
	// FaceOperationWorkTakeover 标识人工接管结果。
	FaceOperationWorkTakeover FaceOperation = "work.takeover"
	// FaceOperationWorkResume 标识工作单交还结果。
	FaceOperationWorkResume FaceOperation = "work.resume"
	// FaceOperationWorkCancel 标识工作单永久取消结果。
	FaceOperationWorkCancel FaceOperation = "work.cancel"
	// FaceOperationWorkList 标识工作单摘要页结果。
	FaceOperationWorkList FaceOperation = "work.list"
	// MaxFaceWorkListLimit 是单页工作单摘要的最大数量。
	MaxFaceWorkListLimit = 20
	// DefaultFaceWorkListLimit 是未指定时的工作单摘要页尺寸。
	DefaultFaceWorkListLimit = MaxFaceWorkListLimit
)

// FaceWorkControl 将显式人工接管、交还或永久取消绑定到所见工作版本。
type FaceWorkControl struct {
	FaceCommandMeta
	WorkID          string `json:"work_id"`
	ExpectedVersion int64  `json:"expected_version"`
}

// FaceWorkList 按持久接纳顺序读取当前会话的工作单摘要。
type FaceWorkList struct {
	FaceCommandMeta
	Before string `json:"before,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// FaceWorkListResult 返回从新到旧的工作单摘要和向前分页的锚点。
type FaceWorkListResult struct {
	Works      []FaceWork `json:"works"`
	NextBefore string     `json:"next_before,omitempty"`
}

func validateFaceWorkControl(v FaceWorkControl) error {
	if !validFaceWorkMeta(v.FaceCommandMeta) || !validFaceReportID(v.WorkID, MaxFaceReportIDBytes) || v.ExpectedVersion < 1 {
		return fmt.Errorf("invalid work control request")
	}
	return nil
}

func validateFaceWorkList(v FaceWorkList) error {
	if !validFaceWorkMeta(v.FaceCommandMeta) || v.Limit < 0 || v.Limit > MaxFaceWorkListLimit ||
		v.Before != "" && !validFaceReportID(v.Before, MaxFaceReportIDBytes) {
		return fmt.Errorf("invalid work list request")
	}
	return nil
}

func validateFaceWorkListResult(page FaceWorkListResult) error {
	if page.Works == nil || len(page.Works) > MaxFaceWorkListLimit {
		return fmt.Errorf("invalid works array")
	}
	if page.NextBefore != "" && (len(page.Works) == 0 || page.NextBefore != page.Works[len(page.Works)-1].WorkID) {
		return fmt.Errorf("invalid work next before anchor")
	}
	seen := make(map[string]struct{}, len(page.Works))
	for index, item := range page.Works {
		if err := validateFaceWork(item); err != nil {
			return fmt.Errorf("works[%d]: %w", index, err)
		}
		if _, duplicate := seen[item.WorkID]; duplicate {
			return fmt.Errorf("duplicate work ID")
		}
		seen[item.WorkID] = struct{}{}
		for _, step := range item.Steps {
			if step.Conclusion != "" || len(step.Evidence) != 0 {
				return fmt.Errorf("work summaries cannot include detailed evidence")
			}
		}
	}
	return nil
}
