/*
MIT License

Copyright (c) 2022 Kazumasa Kohtaka

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
*/

package k8s

import (
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NotOwnedError is returned for an object that exists under a name that the operator wants to use, and that the
// operator does not own: its controller reference does not name the object that the operator would make its owner.
// The operator leaves such an object as it is (ETCD-100 to ETCD-104).
type NotOwnedError struct {
	Kind      string
	Namespace string
	Name      string
}

func (e *NotOwnedError) Error() string {
	return fmt.Sprintf("the %s %s/%s exists and is not owned by the operator", e.Kind, e.Namespace, e.Name)
}

// AsNotOwned returns the NotOwnedError in the chain of an error, or nil when there is none.
func AsNotOwned(err error) *NotOwnedError {
	var notOwned *NotOwnedError
	if errors.As(err, &notOwned) {
		return notOwned
	}
	return nil
}

// CheckOwned returns a NotOwnedError when an object that exists is not controlled by owner, and nil when it is.
func CheckOwned(kind string, obj, owner metav1.Object) error {
	if metav1.IsControlledBy(obj, owner) {
		return nil
	}
	return &NotOwnedError{Kind: kind, Namespace: obj.GetNamespace(), Name: obj.GetName()}
}
