package forwarding

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/forwardpolicy"
)

const policyLimit = forwardpolicy.Limit

type policy forwardpolicy.Policy

func compilePolicy(contents string, reserved map[string]bool) (policy, error) {
	rules, err := forwardpolicy.Compile(contents, reserved)
	return policy(rules), err
}

var errUnmatched = errors.New("request does not match the host command policy")

func (sections policy) hasRules(name string) bool {
	for _, section := range sections[name] {
		if len(section.Rules) > 0 {
			return true
		}
	}
	return false
}

func matchesHeader(words, args []string) bool {
	return len(words) <= len(args) && slices.Equal(words, args[:len(words)])
}

func (rules policy) authorize(args []string) error {
	mapped := make([]string, len(args)-1)
	for _, section := range rules[args[0]] {
		if !matchesHeader(section.Words, args[1:]) {
			continue
		}
		values := args[1+len(section.Words):]
	definitions:
		for _, rule := range section.Rules {
			patterns := rule.Arguments
			if len(patterns) != len(values) {
				continue
			}
			for i, pattern := range patterns {
				if pattern.Pattern == "" {
					if values[i] != pattern.Literal {
						continue definitions
					}
					continue
				}
				compiled, err := regexp.Compile(pattern.Pattern)
				if err != nil {
					return fmt.Errorf("regular expression matching failed: %w", err)
				}
				index := len(section.Words) + i
				if mapped[index] == "" {
					mapped[index] = forwardpolicy.ByteRunes(values[i])
				}
				if !compiled.MatchString(mapped[index]) {
					continue definitions
				}
			}
			return nil
		}
	}
	return errUnmatched
}

type resolution struct {
	args     []string
	log      string
	fallback bool
}

func (rules policy) resolve(args []string) (resolution, error) {
	result := resolution{args: []string{args[0]}, log: "none", fallback: true}
	used := 0
	for _, section := range rules[args[0]] {
		if !matchesHeader(section.Words, args[1:]) {
			continue
		}
		result.args = append(result.args, args[1+used:1+len(section.Words)]...)
		used = len(section.Words)
		result.args = append(result.args, section.Inserts...)
		if section.Log != "" {
			result.log = section.Log
		}
		if section.Fallback != nil {
			result.fallback = *section.Fallback
		}
	}
	result.args = append(result.args, args[1+used:]...)
	_, err := argv.Encode("forwarded command with inserted arguments", result.args)
	return result, err
}
