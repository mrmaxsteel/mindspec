package kernel

func Answer(state State, decision, option string) (Output, error) {
	if !state.Enrolled {
		return Output{}, ErrPreKernel
	}
	if resumed, out, err := resumeSubmission(state, SubmitOptions{Step: decision, Answer: option}); resumed || err != nil {
		return out, pathFailure(err, "", "mindspec next-action")
	}
	var output Output
	err := withActorLock(state, func(s State) error {
		var err error
		output, err = answerLocked(s, decision, option)
		return err
	})
	if err == nil {
		fresh, e := refreshActorState(state)
		err = e
		if err == nil {
			output.Revision = revision(fresh)
		}
	}
	return output, pathFailure(err, "", "mindspec next-action")
}
