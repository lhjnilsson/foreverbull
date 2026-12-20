package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/calendar"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	commonpb "github.com/lhjnilsson/foreverbull/pkg/pb"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	"github.com/lhjnilsson/foreverbull/pkg/service/worker"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type CalendarTest struct {
	suite.Suite

	conn *pgxpool.Pool
	uut  repository.Calendar
}

func (test *CalendarTest) SetupSuite() {
	test_helper.SetupEnvironment(test.T(), &test_helper.Containers{
		Postgres: true,
	})
}

func (test *CalendarTest) SetupTest() {
	var err error
	test.conn, err = pgxpool.New(context.Background(), environment.GetPostgresURL())
	test.Require().NoError(err)
	err = repository.Recreate(context.Background(), test.conn)
	test.Require().NoError(err)

	test.uut = repository.Calendar{Conn: test.conn}
}

func (test *CalendarTest) TearDownTest() {
}

func TestCalendar(t *testing.T) {
	suite.Run(t, new(CalendarTest))
}

func (test *CalendarTest) TestStoreCalendarDate() {
	calendarCode := "XYNS"
	date := pb.CalendarDate{
		Date:  &commonpb.Date{Day: 1, Month: 1, Year: 2020},
		Open:  timestamppb.Now(),
		Close: timestamppb.Now(),
	}
	test.Run("successful", func() {
		err := test.uut.StoreCalendarDate(context.Background(), calendarCode, &date)
		test.Require().NoError(err)
	})
	test.Run("duplicate", func() {
		err := test.uut.StoreCalendarDate(context.Background(), calendarCode, &date)
		test.Require().Error(err)
		test.ErrorContains(err, "duplicate key value violates unique constraint")
	})
}

func (test *CalendarTest) TestListCalendarDates() {
	calendarCode := "XYNS"
	for day := range 10 {
		date := pb.CalendarDate{
			Date:  &commonpb.Date{Day: int32(day + 1), Month: 1, Year: 2020},
			Open:  timestamppb.Now(),
			Close: timestamppb.Now(),
		}
		err := test.uut.StoreCalendarDate(context.Background(), calendarCode, &date)
		test.Require().NoError(err)
	}
	type TestCase struct {
		Start          *commonpb.Date
		End            *commonpb.Date
		ExpectedLength int
		Err            string
	}
	testCases := []TestCase{
		{
			Start:          &commonpb.Date{Day: 1, Month: 1, Year: 2020},
			End:            &commonpb.Date{Day: 10, Month: 1, Year: 2020},
			ExpectedLength: 10,
		},
		{
			Start:          &commonpb.Date{Day: 1, Month: 1, Year: 2020},
			End:            &commonpb.Date{Day: 1, Month: 1, Year: 2020},
			ExpectedLength: 1,
		},
		{
			Start: &commonpb.Date{Day: 1, Month: 1, Year: 2021},
			End:   &commonpb.Date{Day: 1, Month: 2, Year: 2021},
			Err:   "The XYNS calendar ends on 2020-01-10.",
		},
	}

	for i, tc := range testCases {
		test.Run(fmt.Sprintf("case %d", i), func() {
			dates, err := test.uut.ListCalendarDates(context.Background(), calendarCode, tc.Start, tc.End)
			if tc.Err != "" {
				test.Require().EqualError(err, tc.Err)
				test.Require().ErrorIs(err, repository.ErrMissingCalendarDate)
				return
			}
			test.Require().NoError(err)
			test.Len(dates, tc.ExpectedLength)
		})
	}
}

func (test *CalendarTest) TestCalendarHasTradingDates() {
	calendarCode := "XYNS"
	for day := range 20 {
		date := pb.CalendarDate{
			Date:  commonpb.GoTimeToDate(time.Now().Add(time.Hour * 24 * time.Duration(day))),
			Open:  timestamppb.Now(),
			Close: timestamppb.Now(),
		}
		err := test.uut.StoreCalendarDate(context.Background(), calendarCode, &date)
		test.Require().NoError(err)
	}
	assets := repository.Asset{
		Conn: test.conn,
	}
	err := assets.Store(context.Background(), "ABC", "ABC")
	test.Require().NoError(err)
	for day := range 10 {
		ohlc := repository.OHLC{
			Conn: test.conn,
		}
		err := ohlc.Store(context.Background(), "yahoo", "ABC", time.Now().Add(time.Hour*24*time.Duration(day)), 1.2, 1.3, 1.1, 1.2, 1000)
		test.Require().NoError(err)
	}
	type TestCase struct {
		CalendarCode string
		Symbols      []string
		FromDate     *commonpb.Date
		ToDate       *commonpb.Date
		Expected     bool
		ExpectedErr  error
	}
	testCases := []TestCase{
		{
			CalendarCode: calendarCode,
			Symbols:      []string{"ABC"},
			FromDate:     commonpb.GoTimeToDate(time.Now()),
			ToDate:       commonpb.GoTimeToDate(time.Now().Add(time.Hour * 24 * time.Duration(9))),
			Expected:     true,
			ExpectedErr:  nil,
		},
		{
			CalendarCode: calendarCode,
			Symbols:      []string{"ABC"},
			FromDate:     commonpb.GoTimeToDate(time.Now()),
			ToDate:       commonpb.GoTimeToDate(time.Now().Add(time.Hour * 24 * time.Duration(10))),
			Expected:     false,
			ExpectedErr:  repository.ErrMissingTradingDate,
		},
		{
			CalendarCode: calendarCode,
			Symbols:      []string{"ABC"},
			FromDate:     commonpb.GoTimeToDate(time.Now().Add(time.Hour * 24 * time.Duration(0))),
			ToDate:       commonpb.GoTimeToDate(time.Now().Add(time.Hour * 24 * time.Duration(30))),
			Expected:     false,
			ExpectedErr:  repository.ErrMissingCalendarDate,
		},
	}

	for i, tc := range testCases {
		test.Run(fmt.Sprintf("case %d", i), func() {
			missing, err := test.uut.CalendarHasTradingDates(context.Background(), tc.CalendarCode, "yahoo", tc.Symbols, tc.FromDate, tc.ToDate)
			test.Equal(tc.Expected, missing)
			if tc.ExpectedErr != nil {
				test.ErrorIs(err, tc.ExpectedErr)
			} else {
				test.NoError(err)
			}
		})
	}
}

func (test *CalendarTest) TestEmptyDatabaseHasNoSessions() {
	ctx := context.Background()
	asOf := time.Date(2024, time.July, 3, 17, 30, 0, 0, time.UTC)
	_, err := api.NewXNYSCalendar(test.conn).LastSession(ctx, asOf)
	test.Require().ErrorIs(err, worker.ErrCalendarEmpty)
	test.Require().NotErrorIs(err, worker.ErrNoCompletedSession)
	test.Require().EqualError(err, "trading: foreverbull has no XNYS trading sessions stored, so it won't trade. Restart foreverbull with `fbenv stop && fbenv start`, then run `fbull trading run` again.")

	_, err = test.uut.CalendarHasTradingDates(ctx, "XNYS", "yahoo", []string{"ABC"},
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
		&commonpb.Date{Year: 2024, Month: 3, Day: 28},
	)
	test.Require().ErrorIs(err, repository.ErrMissingCalendarDate)
	test.Require().EqualError(err, "foreverbull has no trading calendar stored for XNYS.")

	_, err = test.uut.ListCalendarDates(ctx, "XLON",
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
		&commonpb.Date{Year: 2024, Month: 3, Day: 28},
	)
	test.Require().EqualError(err, "foreverbull has no trading calendar stored for XLON.")

	_, err = test.uut.ListCalendarDates(ctx, "XNYS", nil, &commonpb.Date{Year: 2024, Month: 3, Day: 28})
	test.Require().EqualError(err, "calendar range is missing a start or an end")

	_, err = test.uut.ListCalendarDates(ctx, "XNYS",
		&commonpb.Date{Year: 2024, Month: 3, Day: 28},
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
	)
	test.Require().EqualError(err, "calendar range 2024-03-28 through 2024-03-27 is backwards")
}

func (test *CalendarTest) TestLoadXNYSCalendar() {
	ctx := context.Background()
	other := pb.CalendarDate{
		Date:  &commonpb.Date{Year: 2020, Month: 1, Day: 2},
		Open:  timestamppb.New(time.Date(2020, time.January, 2, 14, 30, 0, 0, time.UTC)),
		Close: timestamppb.New(time.Date(2020, time.January, 2, 21, 0, 0, 0, time.UTC)),
	}
	test.Require().NoError(test.uut.StoreCalendarDate(ctx, "XYNS", &other))

	test.Require().NoError(repository.LoadXNYSCalendar(ctx, test.conn))
	test.Require().NoError(repository.LoadXNYSCalendar(ctx, test.conn))

	var xnys, xyns int
	test.Require().NoError(test.conn.QueryRow(ctx, `SELECT count(*) FROM trading_calendar_date WHERE code = 'XNYS'`).Scan(&xnys))
	test.Require().NoError(test.conn.QueryRow(ctx, `SELECT count(*) FROM trading_calendar_date WHERE code = 'XYNS'`).Scan(&xyns))
	test.Equal(11577, xnys)
	test.Equal(1, xyns)

	refused := []calendar.Session{{
		Date:  time.Date(2024, time.March, 28, 0, 0, 0, 0, time.UTC),
		Open:  time.Date(2024, time.March, 28, 20, 0, 0, 0, time.UTC),
		Close: time.Date(2024, time.March, 28, 13, 30, 0, 0, time.UTC),
	}}
	test.Require().EqualError(test.uut.ReplaceCalendar(ctx, "XNYS", refused), "calendar XNYS session 2024-03-28 close is not after the open")
	test.Require().NoError(test.conn.QueryRow(ctx, `SELECT count(*) FROM trading_calendar_date WHERE code = 'XNYS'`).Scan(&xnys))
	test.Equal(11577, xnys)
	test.Require().EqualError(test.uut.ReplaceCalendar(ctx, "xnys", refused), "calendar code cannot be stored")

	july3, err := test.uut.ListCalendarDates(ctx, "XNYS",
		&commonpb.Date{Year: 2024, Month: 7, Day: 3},
		&commonpb.Date{Year: 2024, Month: 7, Day: 3},
	)
	test.Require().NoError(err)
	test.Require().Len(july3, 1)
	test.Equal(int32(3), july3[0].GetDate().GetDay())
	test.True(july3[0].GetClose().AsTime().Equal(time.Date(2024, time.July, 3, 17, 0, 0, 0, time.UTC)))

	goodFriday, err := test.uut.ListCalendarDates(ctx, "XNYS",
		&commonpb.Date{Year: 2024, Month: 3, Day: 29},
		&commonpb.Date{Year: 2024, Month: 3, Day: 29},
	)
	test.Require().NoError(err)
	test.Empty(goodFriday)

	_, err = test.uut.ListCalendarDates(ctx, "XNYS",
		&commonpb.Date{Year: 1989, Month: 12, Day: 31},
		&commonpb.Date{Year: 1990, Month: 1, Day: 2},
	)
	test.Require().EqualError(err, "1989-12-31 is before the XNYS calendar's first session 1990-01-02.")
	test.Require().ErrorIs(err, repository.ErrMissingCalendarDate)

	_, err = test.uut.ListCalendarDates(ctx, "XNYS",
		&commonpb.Date{Year: 2035, Month: 12, Day: 31},
		&commonpb.Date{Year: 2036, Month: 1, Day: 2},
	)
	test.Require().EqualError(err, "The XNYS calendar ends on 2035-12-31.")

	session, err := api.NewXNYSCalendar(test.conn).LastSession(ctx, time.Date(2024, time.July, 3, 17, 30, 0, 0, time.UTC))
	test.Require().NoError(err)
	test.True(session.Equal(time.Date(2024, time.July, 3, 0, 0, 0, 0, time.UTC)))

	session, err = api.NewXNYSCalendar(test.conn).LastSession(ctx, time.Date(2024, time.March, 29, 21, 0, 0, 0, time.UTC))
	test.Require().NoError(err)
	test.True(session.Equal(time.Date(2024, time.March, 28, 0, 0, 0, 0, time.UTC)))

	assets := repository.Asset{Conn: test.conn}
	test.Require().NoError(assets.Store(ctx, "ABC", "ABC"))
	ohlc := repository.OHLC{Conn: test.conn}
	for _, day := range []int{27, 28} {
		test.Require().NoError(ohlc.Store(ctx, "yahoo", "ABC", time.Date(2024, time.March, day, 0, 0, 0, 0, time.UTC), 1.2, 1.3, 1.1, 1.2, 1000))
	}
	ok, err := test.uut.CalendarHasTradingDates(ctx, "XNYS", "yahoo", []string{"ABC"},
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
		&commonpb.Date{Year: 2024, Month: 3, Day: 28},
	)
	test.Require().NoError(err)
	test.True(ok)

	ok, err = test.uut.CalendarHasTradingDates(ctx, "XNYS", "yahoo", []string{"ABC"},
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
		&commonpb.Date{Year: 2024, Month: 3, Day: 29},
	)
	test.False(ok)
	test.Require().EqualError(err, "The XNYS calendar doesn't include every date from 2024-03-27 through 2024-03-29.")
	test.Require().ErrorIs(err, repository.ErrMissingCalendarDate)

	ok, err = test.uut.CalendarHasTradingDates(ctx, "XLON", "yahoo", []string{"ABC"},
		&commonpb.Date{Year: 2024, Month: 3, Day: 27},
		&commonpb.Date{Year: 2024, Month: 3, Day: 28},
	)
	test.False(ok)
	test.Require().EqualError(err, "foreverbull has no trading calendar stored for XLON.")
}
