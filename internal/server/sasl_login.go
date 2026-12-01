package server

import "github.com/emersion/go-sasl"

// loginServer implements the SASL LOGIN mechanism. Outlook for Windows only
// supports LOGIN, NTLM and OAuth2, so a PLAIN-only server cannot finish
// authentication with it even though the credentials are correct.
//
// The exchange is a strict three-step challenge-response sequence:
//
//	S: + VXNlcm5hbWU6  ("Username:")
//	C: <base64 username>
//	S: + UGFzc3dvcmQ6  ("Password:")
//	C: <base64 password>
//	S: <success or error>
type loginServer struct {
	authenticate func(username, password string) error
	username     string
	step         int
}

func newLoginServer(authenticate func(username, password string) error) sasl.Server {
	return &loginServer{authenticate: authenticate, step: 0}
}

func (s *loginServer) Next(response []byte) ([]byte, bool, error) {
	switch s.step {
	case 0:
		// Some clients send the username as a SASL initial response.
		if len(response) > 0 {
			s.username = string(response)
			s.step = 2
			return []byte("Password:"), false, nil
		}
		s.step = 1
		return []byte("Username:"), false, nil
	case 1:
		s.username = string(response)
		s.step = 2
		return []byte("Password:"), false, nil
	default:
		s.step = 3
		if err := s.authenticate(s.username, string(response)); err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}
}
