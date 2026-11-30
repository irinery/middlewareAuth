package decision

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/irinery/middlewareAuth/internal/security"
)

type openAIQuestion struct {
	Type         string             `json:"type"`
	Name         string             `json:"name"`
	Instructions string             `json:"instructions"`
	Choices      []openAIChoice     `json:"choices,omitempty"`
	Levels       []openAIScoreLevel `json:"levels,omitempty"`
}

type openAIChoice struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

type openAIScoreLevel struct {
	Label string `json:"label"`
}

type openAIAnswer struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Probability   *float64 `json:"probability"`
	Choice        *string  `json:"choice"`
	Score         *float64 `json:"score"`
	Confidence    *float64 `json:"confidence"`
	Probabilities []struct {
		Value       json.RawMessage `json:"value"`
		Label       string          `json:"label"`
		Probability *float64        `json:"probability"`
	} `json:"probabilities"`
}

type openAIRequest struct {
	Model     string           `json:"model"`
	Input     string           `json:"input"`
	Questions []openAIQuestion `json:"questions"`
}

func prepareOpenAI(input Request) (*openAIRequest, error) {
	questions := make([]openAIQuestion, 0, len(input.Questions))
	for name, spec := range input.Questions {
		question, err := translateOpenAIQuestion(name, spec)
		if err != nil {
			return nil, err
		}
		questions = append(questions, question)
	}
	sort.Slice(questions, func(i, j int) bool { return questions[i].Name < questions[j].Name })

	evidence, ok := input.State.(string)
	if !ok {
		raw, err := json.Marshal(input.State)
		if err != nil {
			return nil, security.NewError("ERR_DECISION_REQUEST_INVALID", "state invalido", http.StatusBadRequest)
		}
		evidence = string(raw)
	}
	return &openAIRequest{Model: input.Model, Input: evidence, Questions: questions}, nil
}

func (input *openAIRequest) normalizeResponse(raw []byte) (*Response, error) {
	questions := input.Questions
	byName := make(map[string]openAIQuestion, len(questions))
	for _, question := range questions {
		byName[question.Name] = question
	}
	var upstream struct {
		Model   string          `json:"model"`
		Answers []openAIAnswer  `json:"answers"`
		Usage   json.RawMessage `json:"usage"`
	}
	invalid := security.NewError("ERR_DECISION_RESPONSE_INVALID", "resposta de decisao invalida", http.StatusBadGateway)
	if json.Unmarshal(raw, &upstream) != nil || strings.TrimSpace(upstream.Model) == "" || len(upstream.Answers) != len(questions) {
		return nil, invalid
	}
	answers := make(map[string]map[string]any, len(questions))
	for _, answer := range upstream.Answers {
		question, exists := byName[answer.Name]
		if !exists || answers[answer.Name] != nil {
			return nil, invalid
		}
		normalized := answer.normalize(question)
		if normalized == nil {
			return nil, invalid
		}
		answers[answer.Name] = normalized
	}
	normalized, err := json.Marshal(answers)
	if err != nil {
		return nil, invalid
	}
	return &Response{Model: upstream.Model, Answers: normalized, Usage: upstream.Usage}, nil
}

func translateOpenAIQuestion(name string, spec any) (openAIQuestion, error) {
	invalid := security.NewError("ERR_DECISION_REQUEST_INVALID", "pergunta invalida para OpenAI Decisions: "+name, http.StatusBadRequest)
	raw, err := json.Marshal(spec)
	if err != nil {
		return openAIQuestion{}, invalid
	}
	var source struct {
		Type         string          `json:"type"`
		Instructions string          `json:"instructions"`
		Criteria     json.RawMessage `json:"criteria"`
	}
	if json.Unmarshal(raw, &source) != nil || strings.TrimSpace(source.Instructions) == "" {
		return openAIQuestion{}, invalid
	}
	question := openAIQuestion{Name: name, Type: source.Type, Instructions: source.Instructions}
	switch source.Type {
	case "noul":
		question.Type = "predicate"
	case "choice":
		var criteria map[string]*string
		if json.Unmarshal(source.Criteria, &criteria) != nil || len(criteria) < 2 || len(criteria) > 255 {
			return openAIQuestion{}, invalid
		}
		for value, description := range criteria {
			if description == nil {
				return openAIQuestion{}, invalid
			}
			question.Choices = append(question.Choices, openAIChoice{Value: value, Description: *description})
		}
		sort.Slice(question.Choices, func(i, j int) bool { return question.Choices[i].Value < question.Choices[j].Value })
	case "score":
		var criteria []string
		if json.Unmarshal(source.Criteria, &criteria) != nil || len(criteria) < 2 || len(criteria) > 10 {
			return openAIQuestion{}, invalid
		}
		labels := make(map[string]bool, len(criteria))
		for _, label := range criteria {
			if strings.TrimSpace(label) == "" || labels[label] {
				return openAIQuestion{}, invalid
			}
			labels[label] = true
			question.Levels = append(question.Levels, openAIScoreLevel{Label: label})
		}
	default:
		return openAIQuestion{}, invalid
	}
	return question, nil
}

func (a openAIAnswer) normalize(question openAIQuestion) map[string]any {
	if a.Type == "refusal" {
		return map[string]any{"type": "refusal"}
	}
	if a.Type != question.Type {
		return nil
	}
	switch a.Type {
	case "predicate":
		if isProbability(a.Probability) {
			return map[string]any{"type": "noul", "noul": *a.Probability}
		}
	case "choice":
		if a.Choice == nil || !isProbability(a.Confidence) || len(a.Probabilities) != len(question.Choices) {
			return nil
		}
		options := make(map[string]bool, len(question.Choices))
		for _, option := range question.Choices {
			options[option.Value] = true
		}
		if !options[*a.Choice] {
			return nil
		}
		probabilities := make(map[string]float64, len(a.Probabilities))
		for _, item := range a.Probabilities {
			var value *string
			if json.Unmarshal(item.Value, &value) != nil || value == nil || !options[*value] || !isProbability(item.Probability) {
				return nil
			}
			delete(options, *value)
			probabilities[*value] = *item.Probability
		}
		return map[string]any{"type": "choice", "choice": *a.Choice, "confidence": *a.Confidence, "probabilities": probabilities}
	case "score":
		if a.Score == nil || *a.Score < 0 || *a.Score > float64(len(question.Levels)-1) ||
			!isProbability(a.Confidence) || len(a.Probabilities) != len(question.Levels) {
			return nil
		}
		legend := make([]string, len(question.Levels))
		for i, level := range question.Levels {
			legend[i] = level.Label
		}
		probabilities := make(map[string]float64, len(legend))
		for _, item := range a.Probabilities {
			var index *int
			if json.Unmarshal(item.Value, &index) != nil || index == nil || *index < 0 || *index >= len(legend) ||
				item.Label != legend[*index] || !isProbability(item.Probability) {
				return nil
			}
			probabilities[item.Label] = *item.Probability
		}
		if len(probabilities) != len(legend) {
			return nil
		}
		return map[string]any{"type": "score", "score": *a.Score, "legend": legend, "confidence": *a.Confidence, "probabilities": probabilities}
	}
	return nil
}

func isProbability(value *float64) bool {
	return value != nil && *value >= 0 && *value <= 1
}
