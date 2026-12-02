package models

type ReadingStats struct {
	PeriodFinishedBooks int
	PeriodPagesRead     int
	TotalBooks          int
	PALBooks            int
	InProgressBooks     int
	ToReadBooks         int
	ToBuyBooks          int
	FinishedBooks       int
	Genres              []GenreStat
}

type GenreStat struct {
	Name    string
	Count   int
	Percent int
}
