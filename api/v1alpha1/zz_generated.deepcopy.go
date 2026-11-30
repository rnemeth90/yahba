package v1alpha1

import (
	runtime "k8s.io/apimachinery/pkg/runtime"
)

func (in *YahbaRun) DeepCopyInto(out *YahbaRun) {
	*out = *in
	out.ObjectMeta = *in.ObjectMeta.DeepCopy()
	if in.Spec.Test.HeadersSecretKeyRef != nil {
		out.Spec.Test.HeadersSecretKeyRef = in.Spec.Test.HeadersSecretKeyRef.DeepCopy()
	}
	if in.Spec.Test.BodySecretKeyRef != nil {
		out.Spec.Test.BodySecretKeyRef = in.Spec.Test.BodySecretKeyRef.DeepCopy()
	}
	if in.Status.StartedAt != nil {
		out.Status.StartedAt = in.Status.StartedAt.DeepCopy()
	}
	if in.Status.CompletedAt != nil {
		out.Status.CompletedAt = in.Status.CompletedAt.DeepCopy()
	}
	if in.Status.Summary != nil {
		summary := *in.Status.Summary
		out.Status.Summary = &summary
	}
}

func (in *YahbaRun) DeepCopy() *YahbaRun {
	if in == nil {
		return nil
	}
	out := new(YahbaRun)
	in.DeepCopyInto(out)
	return out
}

func (in *YahbaRun) DeepCopyObject() runtime.Object {
	if copy := in.DeepCopy(); copy != nil {
		return copy
	}
	return nil
}

func (in *YahbaRunList) DeepCopyInto(out *YahbaRunList) {
	*out = *in
	out.ListMeta = in.ListMeta
	if in.Items != nil {
		out.Items = make([]YahbaRun, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

func (in *YahbaRunList) DeepCopy() *YahbaRunList {
	if in == nil {
		return nil
	}
	out := new(YahbaRunList)
	in.DeepCopyInto(out)
	return out
}

func (in *YahbaRunList) DeepCopyObject() runtime.Object {
	if copy := in.DeepCopy(); copy != nil {
		return copy
	}
	return nil
}
