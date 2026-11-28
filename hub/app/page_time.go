package app

import (
	"fmt"
	"time"
)

type pageTime struct {
	ISO, Local, Age string
}

func formatPageTime(value any, now time.Time) pageTime {
	var at time.Time
	switch value := value.(type) {
	case time.Time:
		at = value
	case *time.Time:
		if value != nil {
			at = *value
		}
	}
	return describeTime(at, now, time.Local)
}

func describeTime(at, now time.Time, local *time.Location) pageTime {
	if at.IsZero() {
		return pageTime{}
	}
	age := now.Sub(at)
	relative := "Just now"
	switch {
	case age >= 24*time.Hour:
		relative = fmt.Sprintf("%dd ago", age/(24*time.Hour))
	case age >= time.Hour:
		relative = fmt.Sprintf("%dh ago", age/time.Hour)
	case age >= time.Minute:
		relative = fmt.Sprintf("%dm ago", age/time.Minute)
	}
	return pageTime{
		ISO: at.UTC().Format(time.RFC3339), Local: at.In(local).Format("2 Jan 2006, 15:04"), Age: relative,
	}
}
