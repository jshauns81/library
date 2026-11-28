package app

import (
	"net/url"
	"strconv"
)

type formatChoices struct {
	QueueEbook, QueueAudio, Dialog bool
}

type bookConfirmation struct {
	formatChoices
	Action, Label, Heading, Description, URL, Cancel, CSRF string
	Timeline                                               bool
}

func confirmBook(book seriesBookView, action string, novels, timeline bool, seriesID int, csrf string) (bookConfirmation, bool) {
	result := bookConfirmation{
		Action: action, URL: novelsURL(book.URL, novels),
		Cancel: novelsURL(book.URL, novels), CSRF: csrf, Timeline: timeline,
	}
	if timeline {
		result.Cancel = novelsURL(seriesPath(seriesID), novels) + "#book-" + strconv.Itoa(book.ID)
	}
	switch action {
	case "read":
		if book.State == "" || book.State == "Read" {
			return result, false
		}
		result.Label, result.Heading = "Mark as read", "Mark as read?"
		result.Description = "Save “" + book.Title + "” as Read for you in Book Hoard."
	case "unread":
		if !book.ManualRead {
			return result, false
		}
		result.Label, result.Heading = "Mark as unread", "Mark as unread?"
		result.Description = "Remove your Book Hoard Read record for “" + book.Title + "”. Progress from your Services still counts."
	case "want":
		if !book.QueueEbook && !book.QueueAudio {
			return result, false
		}
		result.Label, result.Heading = "Want this", "Want this Book?"
		result.Description = "Add “" + book.Title + "” to LazyLibrarian as Wanted."
		result.QueueEbook, result.QueueAudio = book.QueueEbook, book.QueueAudio
	default:
		return result, false
	}
	return result, true
}

type bookActionLinks struct {
	Title, ReadURL, ReadAction, ReadLabel, WantURL string
	QueueEbook, QueueAudio                         bool
}

func actionLinks(book seriesBookView, novels, timeline bool) bookActionLinks {
	links := bookActionLinks{Title: book.Title, QueueEbook: book.QueueEbook, QueueAudio: book.QueueAudio}
	query := url.Values{}
	if novels {
		query.Set("novels", "1")
	}
	if timeline {
		query.Set("return", "timeline")
	}
	if book.ManualRead || book.State != "Read" {
		links.ReadAction, links.ReadLabel = "read", "Mark as read"
		if book.ManualRead {
			links.ReadAction, links.ReadLabel = "unread", "Mark as unread"
		}
		query.Set("confirm", links.ReadAction)
		links.ReadURL = book.URL + "?" + query.Encode()
	}
	if book.QueueEbook || book.QueueAudio {
		query.Set("confirm", "want")
		links.WantURL = book.URL + "?" + query.Encode()
	}
	return links
}
