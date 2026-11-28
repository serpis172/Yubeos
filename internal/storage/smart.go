package storage

import "encoding/json"

// ParseSMARTJSON reads the subset of `smartctl -j -H -A` we display. It returns ok=false for output that is not
// smartctl JSON (e.g. a wrapper's error message), so a broken smartctl never breaks the disk list.
func ParseSMARTJSON(raw []byte) (passed bool, tempC, powerOnHours int, ok bool) {
	var v struct {
		SmartStatus struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temperature struct {
			Current *int `json:"current"`
		} `json:"temperature"`
		PowerOnTime struct {
			Hours *int `json:"hours"`
		} `json:"power_on_time"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.SmartStatus.Passed == nil {
		return false, 0, 0, false
	}
	passed = *v.SmartStatus.Passed
	if v.Temperature.Current != nil {
		tempC = *v.Temperature.Current
	}
	if v.PowerOnTime.Hours != nil {
		powerOnHours = *v.PowerOnTime.Hours
	}
	return passed, tempC, powerOnHours, true
}
