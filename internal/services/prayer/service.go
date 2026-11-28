package prayer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"crazyzbot-go/internal/services"
)

const defaultBaseURL = "https://api.myquran.com/v2"

type CityResponse struct {
	Status bool   `json:"status"`
	Data   []City `json:"data"`
}

type CityDetailResponse struct {
	Status bool `json:"status"`
	Data   City `json:"data"`
}

type City struct {
	ID     string `json:"id"`
	Lokasi string `json:"lokasi"`
}

type ScheduleResponse struct {
	Status bool `json:"status"`
	Data   struct {
		Jadwal Schedule `json:"jadwal"`
	} `json:"data"`
}

type Schedule struct {
	Imsak   string `json:"imsak"`
	Subuh   string `json:"subuh"`
	Dzuhur  string `json:"dzuhur"`
	Ashar   string `json:"ashar"`
	Maghrib string `json:"maghrib"`
	Isya    string `json:"isya"`
	Tanggal string `json:"tanggal"`
}

type Service struct {
	baseURL    string
	httpClient *http.Client
}

func NewService() *Service {
	return &Service{}
}

func (s *Service) apiBaseURL() string {
	if s.baseURL != "" {
		return s.baseURL
	}
	return defaultBaseURL
}

func (s *Service) client() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

func (s *Service) GetCityByID(ctx context.Context, cityID string) (*services.City, error) {
	endpoint := fmt.Sprintf("%s/sholat/kota/%s", s.apiBaseURL(), url.PathEscape(cityID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d for city %s", resp.StatusCode, cityID)
	}

	var res CityDetailResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	if !res.Status || res.Data.ID == "" {
		return nil, fmt.Errorf("city not found: %s", cityID)
	}

	return &services.City{
		ID:     res.Data.ID,
		Lokasi: res.Data.Lokasi,
	}, nil
}

func (s *Service) GetCityID(ctx context.Context, city string) (string, error) {
	resp, err := http.Get("https://api.myquran.com/v2/sholat/kota/cari/" + city)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var res CityResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}
	if len(res.Data) == 0 {
		return "", fmt.Errorf("city not found")
	}
	return res.Data[0].ID, nil
}

func (s *Service) SearchCity(ctx context.Context, keyword string) ([]services.City, error) {
	resp, err := http.Get("https://api.myquran.com/v2/sholat/kota/cari/" + keyword)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var res CityResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}

	var cities []services.City
	for _, c := range res.Data {
		cities = append(cities, services.City{
			ID:     c.ID,
			Lokasi: c.Lokasi,
		})
	}
	return cities, nil
}

func (s *Service) GetSchedule(ctx context.Context, cityID string) (*services.PrayerSchedule, error) {
	now := time.Now()
	return s.GetScheduleByDate(ctx, cityID, now)
}

func (s *Service) GetScheduleByDate(ctx context.Context, cityID string, date time.Time) (*services.PrayerSchedule, error) {
	url := fmt.Sprintf("https://api.myquran.com/v2/sholat/jadwal/%s/%d/%d/%d",
		cityID, date.Year(), date.Month(), date.Day())

	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var res ScheduleResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}

	sched := res.Data.Jadwal
	return &services.PrayerSchedule{
		CityID:  cityID,
		Date:    sched.Tanggal,
		Imsak:   sched.Imsak,
		Fajr:    sched.Subuh,
		Dhuhr:   sched.Dzuhur,
		Asr:     sched.Ashar,
		Maghrib: sched.Maghrib,
		Isha:    sched.Isya,
	}, nil
}
