// SPDX-License-Identifier: MPL-2.0

package store

import (
	"hash/maphash"
	"math"
	"reflect"
	"sync"
	"time"
)

// hash is a value's fingerprint while this process runs: what a save
// compares with the last one, without encoding anything. Every exported
// field counts; an empty list and none are the same.
func (db *DB) hash(value any) uint64 { return db.hashOf(reflect.ValueOf(value)) }

func mix(sum, value uint64) uint64 {
	sum = (sum ^ value) * 0x9e3779b97f4a7c15
	return sum ^ sum>>29
}

func (db *DB) hashOf(value reflect.Value) uint64 {
	switch value.Kind() {
	case reflect.String:
		return maphash.String(db.seed, value.String())
	case reflect.Bool:
		if value.Bool() {
			return 1
		}
		return 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return uint64(value.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return value.Uint()
	case reflect.Float32, reflect.Float64:
		return math.Float64bits(value.Float())
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return maphash.Bytes(db.seed, value.Bytes())
		}
		fallthrough
	case reflect.Array:
		sum := uint64(value.Len())
		for i := range value.Len() {
			sum = mix(sum, db.hashOf(value.Index(i)))
		}
		return sum
	case reflect.Map:
		sum := uint64(value.Len())
		for entries := value.MapRange(); entries.Next(); { // in any order
			sum += mix(mix(1, db.hashOf(entries.Key())), db.hashOf(entries.Value()))
		}
		return sum
	case reflect.Pointer, reflect.Interface:
		if value.IsNil() {
			return 0
		}
		return mix(2, db.hashOf(value.Elem()))
	case reflect.Struct:
		if value.Type() == timeType { // asked first: Interface copies the struct
			return uint64(value.Interface().(time.Time).UnixNano())
		}
		sum := uint64(3)
		for _, field := range exportedFields(value.Type()) {
			sum = mix(sum, db.hashOf(value.Field(field)))
		}
		return sum
	}
	return 0
}

var timeType = reflect.TypeFor[time.Time]()

var fieldsOf sync.Map // reflect.Type → []int

func exportedFields(kind reflect.Type) []int {
	if known, ok := fieldsOf.Load(kind); ok {
		return known.([]int)
	}
	var fields []int
	for i := range kind.NumField() {
		if kind.Field(i).IsExported() {
			fields = append(fields, i)
		}
	}
	fieldsOf.Store(kind, fields)
	return fields
}
