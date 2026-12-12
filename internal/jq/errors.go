package jq

import "errors"

var errTrailingData = errors.New("unexpected trailing data")

var errWantObject = errors.New("want a JSON object")
