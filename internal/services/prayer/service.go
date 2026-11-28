package prayer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"crazyzbot-go/internal/services"
)

const defaultBaseURL = "https://api.myquran.com/v2"

var (
	defaultHTTPClient = &http.Client{Timeout: 10 * time.Second}
	locWIB            = loadLocationOrFixed("Asia/Jakarta", "UTC+7", 7*3600)
	locWITA           = loadLocationOrFixed("Asia/Makassar", "UTC+8", 8*3600)
	locWIT            = loadLocationOrFixed("Asia/Jayapura", "UTC+9", 9*3600)
)

func loadLocationOrFixed(name, fallbackName string, offsetSeconds int) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.FixedZone(fallbackName, offsetSeconds)
}

// LocationForRegion maps an Indonesian province name (daerah) to its IANA time
// zone, falling back to fixed-offset zones if tzdata is unavailable.
func LocationForRegion(daerah string) *time.Location {
	region := strings.ToUpper(strings.TrimSpace(daerah))
	if strings.Contains(region, "MALUKU") || strings.Contains(region, "PAPUA") {
		return locWIT
	}
	if strings.Contains(region, "SULAWESI") {
		return locWITA
	}
	switch region {
	case "BALI",
		"NUSA TENGGARA BARAT",
		"NUSA TENGGARA TIMUR",
		"KALIMANTAN SELATAN",
		"KALIMANTAN TIMUR",
		"KALIMANTAN UTARA",
		"GORONTALO":
		return locWITA
	}
	return locWIB
}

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
		Lokasi string   `json:"lokasi"`
		Daerah string   `json:"daerah"`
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
	now        func() time.Time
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
	return defaultHTTPClient
}

func (s *Service) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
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
	endpoint := fmt.Sprintf("%s/sholat/kota/cari/%s", s.apiBaseURL(), url.PathEscape(city))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}

	resp, err := s.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected status code %d for city %s", resp.StatusCode, city)
	}

	var res CityResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}
	if !res.Status || len(res.Data) == 0 {
		return "", fmt.Errorf("city not found")
	}
	return res.Data[0].ID, nil
}

func (s *Service) SearchCity(ctx context.Context, keyword string) ([]services.City, error) {
	endpoint := fmt.Sprintf("%s/sholat/kota/cari/%s", s.apiBaseURL(), url.PathEscape(keyword))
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
		return nil, fmt.Errorf("unexpected status code %d for keyword %s", resp.StatusCode, keyword)
	}

	var res CityResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	if !res.Status {
		return nil, fmt.Errorf("city search failed for %q", keyword)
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
	now := s.currentTime()
	wibNow := now.In(LocationForRegion(""))
	sched, err := s.GetScheduleByDate(ctx, cityID, wibNow)
	if err != nil {
		return nil, err
	}

	cityNow := now.In(LocationForRegion(sched.Daerah))
	if cityNow.Year() != wibNow.Year() || cityNow.Month() != wibNow.Month() || cityNow.Day() != wibNow.Day() {
		return s.GetScheduleByDate(ctx, cityID, cityNow)
	}
	return sched, nil
}

func (s *Service) GetScheduleByDate(ctx context.Context, cityID string, date time.Time) (*services.PrayerSchedule, error) {
	endpoint := fmt.Sprintf("%s/sholat/jadwal/%s/%d/%d/%d",
		s.apiBaseURL(), url.PathEscape(cityID), date.Year(), date.Month(), date.Day())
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
		return nil, fmt.Errorf("unexpected status code %d for schedule %s", resp.StatusCode, cityID)
	}

	var res ScheduleResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	if !res.Status {
		return nil, fmt.Errorf("schedule not found for city %s", cityID)
	}

	sched := res.Data.Jadwal
	return &services.PrayerSchedule{
		CityID:  cityID,
		Lokasi:  res.Data.Lokasi,
		Daerah:  res.Data.Daerah,
		Date:    sched.Tanggal,
		Imsak:   sched.Imsak,
		Fajr:    sched.Subuh,
		Dhuhr:   sched.Dzuhur,
		Asr:     sched.Ashar,
		Maghrib: sched.Maghrib,
		Isha:    sched.Isya,
	}, nil
}
