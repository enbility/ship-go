package ship

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"gitlab.com/c0b/go-ordered-json"
)

// convert incoming EEBUS json format into standard json format
func JsonFromEEBUSJson(data []byte) []byte {
	// The PMCP device mistakenly adds an `0x00` byte at the end of many
	// messages. Trim it first so the remaining bytes are valid JSON.
	data = bytes.Trim(data, "\x00")

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var result bytes.Buffer
	if _, err := eebusValueToJson(dec, &result, 0); err != nil || dec.More() {
		// leave invalid json to the caller's unmarshal error
		return data
	}

	return result.Bytes()
}

// maxEEBUSJsonDepth bounds the recursion on peer input, well below encoding/json's own limit
const maxEEBUSJsonDepth = 1000

var errEEBUSJsonTooDeep = errors.New("eebus json nested too deeply")

// eebusValueToJson writes the next value from dec in standard json format and reports
// whether it was an object. Walking tokens keeps string values untouched.
func eebusValueToJson(dec *json.Decoder, out *bytes.Buffer, depth int) (bool, error) {
	if depth > maxEEBUSJsonDepth {
		return false, errEEBUSJsonTooDeep
	}

	tok, err := dec.Token()
	if err != nil {
		return false, err
	}

	switch tok {
	case json.Delim('{'):
		out.WriteByte('{')
		for i := 0; dec.More(); i++ {
			key, err := dec.Token()
			if err != nil {
				return false, err
			}
			if i > 0 {
				out.WriteByte(',')
			}
			b, _ := json.Marshal(key)
			out.Write(b)
			out.WriteByte(':')
			if _, err := eebusValueToJson(dec, out, depth+1); err != nil {
				return false, err
			}
		}
		_, err := dec.Token()
		out.WriteByte('}')
		return true, err

	case json.Delim('['):
		start := out.Len()
		out.WriteByte('[')
		var ends []int // end offset of each item in out
		allObjects := true
		for dec.More() {
			if len(ends) > 0 {
				out.WriteByte(',')
			}
			isObject, err := eebusValueToJson(dec, out, depth+1)
			if err != nil {
				return false, err
			}
			allObjects = allObjects && isObject
			ends = append(ends, out.Len())
		}
		if _, err := dec.Token(); err != nil {
			return false, err
		}

		if !allObjects {
			out.WriteByte(']')
			return false, nil
		}

		// an array of objects (or an empty array) is an EEBUS object: merge its members
		items := bytes.Clone(out.Bytes()[start:])
		out.Truncate(start)
		out.WriteByte('{')
		from, written := 1, false
		for _, end := range ends {
			item := items[from : end-start]
			from = end - start + 1
			if len(item) > 2 {
				if written {
					out.WriteByte(',')
				}
				out.Write(item[1 : len(item)-1])
				written = true
			}
		}
		out.WriteByte('}')
		return false, nil

	default:
		b, err := json.Marshal(tok)
		out.Write(b)
		return false, err
	}
}

// convert objects in json to be arrays with each field being an array alement as eebus expects it
func process_eebus_json_hierarchie_level(data interface{}) interface{} {
	temp := data
	switch temp.(type) {
	case *ordered.OrderedMap:
		var new_array = make([]interface{}, 0)

		orderedData := data.(*ordered.OrderedMap)
		iter := orderedData.EntriesIter()
		for {
			pair, ok := iter()
			if !ok {
				break
			}
			var new_value = process_eebus_json_hierarchie_level(pair.Value)
			var new_object = map[string]interface{}{pair.Key: new_value}
			new_array = append(new_array, new_object)
		}
		return new_array

	case []interface{}:
		var new_array = make([]interface{}, 0)
		for _, value := range data.([]interface{}) {
			var new_value = process_eebus_json_hierarchie_level(value)
			new_array = append(new_array, new_value)
		}
		return new_array
	default:
		return data
	}
}

// convert json into the EEBUS json format
func JsonIntoEEBUSJson(data []byte) (string, error) {
	// EEBUS defines the items to be ordered in the array,
	// so we can't use map[string]interface{} as that would
	// cause a random order when Unmarshalling
	var temp = ordered.NewOrderedMap()

	if err := json.Unmarshal(data, &temp); err != nil {
		return "", err
	}

	var result = process_eebus_json_hierarchie_level(temp)

	var b, err = json.Marshal(result)
	if err != nil {
		return "", err
	}

	var json = string(b)

	// we are lazy: fix the first item being put into an array
	json = strings.TrimPrefix(json, "[")
	json = strings.TrimSuffix(json, "]")

	return json, nil
}
