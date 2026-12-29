package graph

import (
	"tsunagu/backend/internal/api/graph/model"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

func toFilterNode(n *sandboxv1.FilterNode) model.FilterNode {
	switch k := n.GetKind().(type) {
	case *sandboxv1.FilterNode_Header:
		return &model.HeaderFilter{Name: n.GetName()}
	case *sandboxv1.FilterNode_Separator:
		return &model.SeparatorFilter{Name: n.GetName()}
	case *sandboxv1.FilterNode_Select:
		return &model.SelectFilter{
			Name:   n.GetName(),
			Values: k.Select.GetValues(),
			State:  k.Select.GetState(),
		}
	case *sandboxv1.FilterNode_Text:
		return &model.TextFilter{Name: n.GetName(), State: k.Text.GetState()}
	case *sandboxv1.FilterNode_Checkbox:
		return &model.CheckBoxFilter{Name: n.GetName(), State: k.Checkbox.GetState()}
	case *sandboxv1.FilterNode_Tristate:
		return &model.TriStateFilter{Name: n.GetName(), State: k.Tristate.GetState()}
	case *sandboxv1.FilterNode_Group:
		children := make([]model.FilterNode, 0, len(k.Group.GetChildren()))
		for _, c := range k.Group.GetChildren() {
			children = append(children, toFilterNode(c))
		}
		return &model.GroupFilter{Name: n.GetName(), Children: children}
	case *sandboxv1.FilterNode_Sort:
		s := k.Sort
		result := &model.SortFilter{Name: n.GetName(), Values: s.GetValues(), HasState: s.GetHasState()}
		if s.GetHasState() {
			idx := s.GetIndex()
			asc := s.GetAscending()
			result.Index = &idx
			result.Ascending = &asc
		}
		return result
	default:
		return &model.HeaderFilter{Name: n.GetName()}
	}
}

func toFilterNodes(ns []*sandboxv1.FilterNode) []model.FilterNode {
	out := mapAll(ns, toFilterNode)
	return out
}

func toSourcePreferenceType(s string) model.SourcePreferenceType {
	switch s {
	case "multiselect":
		return model.SourcePreferenceTypeMultiSelect
	case "switch":
		return model.SourcePreferenceTypeSwitch
	case "edittext":
		return model.SourcePreferenceTypeEditText
	default:
		return model.SourcePreferenceTypeList
	}
}

func toSourcePreference(p *sandboxv1.SourcePreference) *model.SourcePreference {
	return &model.SourcePreference{
		Key:          p.GetKey(),
		Title:        p.GetTitle(),
		Summary:      p.GetSummary(),
		Type:         toSourcePreferenceType(p.GetType()),
		Entries:      p.GetEntries(),
		EntryValues:  p.GetEntryValues(),
		CurrentValue: p.GetCurrentValue(),
		DefaultValue: p.GetDefaultValue(),
	}
}

func toSourcePreferences(ps []*sandboxv1.SourcePreference) []*model.SourcePreference {
	out := mapAll(ps, toSourcePreference)
	return out
}

func toProtoFilterNode(in *model.FilterInput) *sandboxv1.FilterNode {
	n := &sandboxv1.FilterNode{Name: in.Name}
	switch {
	case in.Select != nil:
		n.Kind = &sandboxv1.FilterNode_Select{Select: &sandboxv1.SelectFilter{State: in.Select.State}}
	case in.Text != nil:
		n.Kind = &sandboxv1.FilterNode_Text{Text: &sandboxv1.TextFilter{State: in.Text.State}}
	case in.Checkbox != nil:
		n.Kind = &sandboxv1.FilterNode_Checkbox{Checkbox: &sandboxv1.CheckBoxFilter{State: in.Checkbox.State}}
	case in.Tristate != nil:
		n.Kind = &sandboxv1.FilterNode_Tristate{Tristate: &sandboxv1.TriStateFilter{State: in.Tristate.State}}
	case in.Group != nil:
		children := make([]*sandboxv1.FilterNode, 0, len(in.Group.Children))
		for _, c := range in.Group.Children {
			children = append(children, toProtoFilterNode(c))
		}
		n.Kind = &sandboxv1.FilterNode_Group{Group: &sandboxv1.GroupFilter{Children: children}}
	case in.Sort != nil:
		sf := &sandboxv1.SortFilter{HasState: in.Sort.HasState}
		if in.Sort.HasState {
			if in.Sort.Index != nil {
				sf.Index = *in.Sort.Index
			}
			if in.Sort.Ascending != nil {
				sf.Ascending = *in.Sort.Ascending
			}
		}
		n.Kind = &sandboxv1.FilterNode_Sort{Sort: sf}
	}
	return n
}

func toProtoFilterNodes(ins []*model.FilterInput) []*sandboxv1.FilterNode {
	out := mapAll(ins, toProtoFilterNode)
	return out
}
