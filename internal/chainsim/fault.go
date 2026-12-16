package chainsim

// Fault - сбой HTTP-уровня: следующие Count запросов получают Status
// (429, 500, 503 ...) либо зависают до отмены запроса клиентом (Hang).
// Count < 0 - пока не снимут
type Fault struct {
	Status int
	Hang   bool
	Count  int
}

// SetFault включает сбой; нулевое значение выключает
func (s *Sim) SetFault(f Fault) {
	s.fmu.Lock()
	defer s.fmu.Unlock()
	s.fault = f
}

// takeFault списывает один запрос из активного сбоя
func (s *Sim) takeFault() (Fault, bool) {
	s.fmu.Lock()
	defer s.fmu.Unlock()
	f := s.fault
	if f.Count == 0 || (f.Status == 0 && !f.Hang) {
		return Fault{}, false
	}
	if s.fault.Count > 0 {
		s.fault.Count--
	}
	return f, true
}
