// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import "encoding/json"

// MarshalJSON renders the observation with the Python dict's key set and order.
func (o Observation) MarshalJSON() ([]byte, error) {
	object := &JSONObject{Values: map[string]any{}}
	add := func(key string, value any) {
		object.Keys = append(object.Keys, key)
		object.Values[key] = value
	}
	add("grade", o.Grade)
	add("kind", o.Kind)
	add("ref", o.Ref)
	add("ts", o.TS)
	if o.Repo != "" {
		add("repo", o.Repo)
	}
	boxes := o.Boxes
	if boxes == nil {
		boxes = []string{}
	}
	add("boxes", boxes)
	if o.Paths != nil {
		add("paths", o.Paths)
	}
	add("text", o.Text)
	return []byte(PyJSON(object, false, false)), nil
}

// MarshalJSON renders the claim result with Python's key set and order.
func (c ClaimResult) MarshalJSON() ([]byte, error) {
	object := &JSONObject{Values: map[string]any{}}
	object.Keys = []string{"input", "result", "grade"}
	object.Values["input"] = c.Input
	object.Values["result"] = c.Result
	var grade any
	if c.Grade != nil {
		grade = *c.Grade
	}
	object.Values["grade"] = grade
	return []byte(PyJSON(object, false, false)), nil
}

// MarshalJSON renders an ordered JSON object through the Python encoder.
func (o *JSONObject) MarshalJSON() ([]byte, error) {
	return []byte(PyJSON(o, false, false)), nil
}

// MarshalIndent renders the report as Python's json.dumps(indent=2, ensure_ascii=False).
func MarshalIndent(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	decoded, ok := DecodeJSON(string(body))
	if !ok {
		return "", &UnknownError{Message: "report is not JSON"}
	}
	return PyJSONIndent(decoded, false, false), nil
}
