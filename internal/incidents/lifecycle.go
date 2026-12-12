package incidents

import "errors"

const (
	StatusOpen      = "open"
	StatusDiagnosed = "diagnosed"
	StatusClosed    = "closed"
)

var (
	ErrInvalidTransition = errors.New("incidents: invalid lifecycle transition")
	ErrSignalRejected    = errors.New("incidents: closed incident cannot receive signals")
)

var transitions = map[string]map[string]bool{
	StatusOpen:      {StatusDiagnosed: true, StatusClosed: true},
	StatusDiagnosed: {StatusClosed: true},
}

func CanTransition(from, to string) bool {
	return transitions[from][to]
}

func CanReceiveSignal(status string) bool {
	return status == StatusOpen || status == StatusDiagnosed
}

func CanStoreDiagnosis(status string) bool {
	return CanReceiveSignal(status)
}
