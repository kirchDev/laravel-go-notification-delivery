package delivery

import (
	"fmt"
	"reflect"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

// identify returns the morph type and key a notifiable is stored under.
//
// The type is the model's morph name: its MorphName method, or its struct
// name in snake case, such as "user", as the model package names it. The key
// is nil for anything that has nothing to store against: a notifiable that is
// not a model, such as notification.Routes, and a model that was never saved.
// A nil key means "nothing to persist", not "key zero".
func identify(notifiable any) (morphType string, key any) {
	v := reflect.ValueOf(notifiable)
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "", nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return "", nil
	}

	t := v.Type()
	morphType = morphName(t)
	field, err := model.KeyField(t)
	if err != nil {
		return morphType, nil
	}
	value := v.FieldByIndex(field.Index)
	if value.IsZero() {
		return morphType, nil
	}

	return morphType, value.Interface()
}

// morphName returns the name the model package stores for model type t in a
// polymorphic type column, so FindMorph loads the notifiable back by it.
func morphName(t reflect.Type) string {
	if named, ok := reflect.New(t).Interface().(interface{ MorphName() string }); ok {
		return named.MorphName()
	}

	return db.ColumnName(t.Name())
}

// keyString returns a key as the text a frontend and a broadcast channel name
// carry.
func keyString(key any) string {
	switch k := key.(type) {
	case nil:
		return ""
	case []byte:
		return string(k)
	default:
		return fmt.Sprint(k)
	}
}
