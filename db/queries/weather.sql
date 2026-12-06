-- name: WeatherSpans :many
-- DB:weather.ts weatherSpans: the weather_log rows that touch [from, to), still running ones included, in time order.
SELECT started_at, ended_at, condition FROM weather_log
WHERE started_at < @to_ts::timestamptz AND (ended_at IS NULL OR ended_at > @from_ts::timestamptz)
ORDER BY started_at;
