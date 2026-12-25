package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// AskUserTool is answered by the front end instead of the executor.
const AskUserTool = "ask_user"

const maxQuestionOptions = 9 // one digit selects an option

// Question is something the model wants to know from the user.
type Question struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// ParseQuestion reads the arguments of an ask_user call.
func ParseQuestion(argsJSON string) (Question, error) {
	var q Question
	if err := json.Unmarshal([]byte(argsJSON), &q); err != nil {
		return q, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(q.Question) == "" {
		return q, errors.New("question is required")
	}
	if len(q.Options) > maxQuestionOptions {
		return q, fmt.Errorf("too many options: at most %d are possible", maxQuestionOptions)
	}
	return q, nil
}
