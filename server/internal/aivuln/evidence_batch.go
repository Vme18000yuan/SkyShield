package aivuln

import (
	"encoding/json"
	"fmt"
)

// evidenceBatch bounds the exact JSON persisted in the report. Encoding each
// item once accounts for escaping and stops reading as soon as the batch is full.
type evidenceBatch struct {
	data json.RawMessage
}

func (b *evidenceBatch) add(item Evidence) error {
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}
	comma := len(b.data) > 2
	size := max(len(b.data), 2) + len(encoded) // include the array brackets
	if comma {
		size++
	}
	if size > maxReportEvidenceBytes {
		return fmt.Errorf("证据快照总大小超过限制：每批最多 %d MiB（%d 字节），加入当前证据后为 %d 字节；请减少本批证据并分批提交", maxReportEvidenceBytes>>20, maxReportEvidenceBytes, size)
	}
	if len(b.data) == 0 {
		b.data = append(b.data, '[')
	} else {
		b.data = b.data[:len(b.data)-1] // replace the previous closing bracket
	}
	if comma {
		b.data = append(b.data, ',')
	}
	b.data = append(b.data, encoded...)
	b.data = append(b.data, ']')
	return nil
}

func (b *evidenceBatch) json() json.RawMessage {
	if len(b.data) == 0 {
		return json.RawMessage("[]")
	}
	return b.data
}
