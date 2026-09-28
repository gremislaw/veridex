package entity

// Heads - вершины цепочки по мнению источника. Safe и Finalized равны nil, если
// сеть не поддерживает соответствующие теги
type Heads struct {
	Latest    Header
	Safe      *Header
	Finalized *Header
}
