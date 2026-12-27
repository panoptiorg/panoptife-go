package flow

import (
	"strings"

	"golang.org/x/tools/go/ssa"

	"github.com/panoptiorg/panoptife-go/internal/frameworks"
)

// onlyTopics gives the topic for each row of the table whose handles all have the
// same one. A program often makes its writer in main and calls it through a field
// or an interface. A handle without a topic does not count: its messages name one.
func onlyTopics(fns []*ssa.Function) map[*frameworks.TopicCall]string {
	out := map[*frameworks.TopicCall]string{}
	for i := range frameworks.TopicCalls {
		tc := &frameworks.TopicCalls[i]
		if tc.Role != frameworks.Bind && tc.Role != frameworks.Each {
			if topic, ok := onlyTopic(tc, fns); ok {
				out[tc] = topic
			}
		}
	}
	return out
}

func onlyTopic(tc *frameworks.TopicCall, fns []*ssa.Function) (string, bool) {
	only := ""
	for _, fn := range fns {
		for _, blk := range fn.Blocks {
			for _, in := range blk.Instrs {
				v, ok := in.(ssa.Value)
				if !ok || !tc.IsHandle(v) {
					continue
				}
				topics, unresolved, found := handleTopicsFound(tc, v)
				if !found || unresolved != nil || len(named(topics)) != len(topics) {
					return "", false
				}
				for _, t := range topics {
					if only != "" && only != t {
						return "", false
					}
					only = t
				}
			}
		}
	}
	return only, only != ""
}

// topicsBehind gives the topic of a handle that is not visible at the call.
func (ti *TopicIndex) topicsBehind(tc *frameworks.TopicCall) []string {
	if ti != nil && ti.only[tc] != "" {
		return []string{ti.only[tc]}
	}
	return nil
}

// Sent gives the argument with the message, or with the list of messages, and the
// topics that the call sends it to. nil: the call sends nothing, or the program
// does not say the topic.
func (ti *TopicIndex) Sent(cc *ssa.CallCommon) (ssa.Value, []string) {
	tc, recv, args, ok := frameworks.MatchTopicCall(frameworks.TopicCalls, cc)
	if !ok {
		tc, ok = frameworks.MatchTopicMethod(frameworks.TopicCalls, cc)
		recv, args = nil, cc.Args
	}
	if !ok || tc.Role != frameworks.Produce || tc.PayloadArg >= len(args) {
		return nil, nil
	}
	topics, unresolved := produceTopics(tc, recv, args)
	if len(topics) == 0 && unresolved == nil {
		topics = ti.topicsBehind(tc)
	}
	if topics = named(topics); len(topics) == 0 {
		return nil, nil
	}
	return args[tc.PayloadArg], topics
}

// named leaves out the topics whose name is from the environment.
func named(topics []string) []string {
	var out []string
	for _, t := range topics {
		if !strings.Contains(t, "${env:") {
			out = append(out, t)
		}
	}
	return out
}

// Received gives the topics of the messages that a call in fn gets.
func (ti *TopicIndex) Received(fn *ssa.Function, cc *ssa.CallCommon) []string {
	if cb := ti.callbackOf(fn); cb != nil && !cb.param && frameworks.MatchCallee(cc, cb.pkgs, cb.recv[0], cb.recv[1]) {
		return named(cb.topics)
	}
	tc, recv, _, ok := frameworks.MatchTopicCall(frameworks.TopicCalls, cc)
	if !ok {
		tc, ok = frameworks.MatchTopicMethod(frameworks.TopicCalls, cc)
		recv = nil
	}
	if !ok || tc.Role != frameworks.Consume && tc.Role != frameworks.ConsumeRecv {
		return nil
	}
	topics, _, found := handleTopicsFound(tc, recv)
	if !found {
		topics = ti.topicsBehind(tc)
	}
	return named(topics)
}
