package monobanktest

import "net"

func Listener(s *Server) net.Listener { return s.srv.Listener }
