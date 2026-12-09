package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"

	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadVideo(w http.ResponseWriter, r *http.Request) {
	const maxMemoryPerFile = 10 << 30
	r.Body = http.MaxBytesReader(w, r.Body, maxMemoryPerFile)
	videoIDString := r.PathValue("videoID")
	videoID, err := uuid.Parse(videoIDString)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid ID", err)
		return
	}

	token, err := auth.GetBearerToken(r.Header)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't find JWT", err)
		return
	}

	userID, err := auth.ValidateJWT(token, cfg.jwtSecret)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't validate JWT", err)
		return
	}

	fmt.Println("uploading vido file for video", videoID, "by user", userID)

	storedVideo, err := cfg.db.GetVideo(videoID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			respondWithError(w, http.StatusNotFound, "Invalid video id, resource does not exist", err)
			return
		}
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	if storedVideo.UserID != userID {
		respondWithError(w,
			http.StatusUnauthorized,
			"Unauthorized", fmt.Errorf(`Unauthorized user, tried to access resource: sub: %s, userId: %s`, userID.String(), storedVideo.ID.String()))
		return
	}

	file, header, err := r.FormFile("video")
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	defer file.Close()

	contentType := header.Header.Get("Content-Type")

	if contentType == "" {
		respondWithError(w, http.StatusBadRequest, "Invalid Content-Type HHTP Header", fmt.Errorf(`Invalid Content-Type, expected non empty, but got: ""`))
		return
	}
	mediatype, _, err := mime.ParseMediaType(contentType)
	if mediatype != "video/mp4" {
		respondWithError(w, http.StatusBadRequest,
			`Invalid Content-Type HHTP Header, expected: "video/mp4"`,
			fmt.Errorf(`Invalid Content-Type, expected: "video/mp4", but got: %s`, mediatype))
		return
	}

	temp, err := os.CreateTemp("", "tubely.*")
	if err != nil {
		log.Printf("Failed to create file in temp. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	defer os.Remove(temp.Name())
	defer temp.Close()

	_, err = io.Copy(temp, file)
	if err != nil {
		log.Printf("Failed to copy file to temp. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	_, err = temp.Seek(0, io.SeekStart)
	if err != nil {
		log.Printf("Failed to set file pointer to start. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	ratio, err := getVideoAspectRatio(temp.Name())
	if err != nil {
		log.Printf("Failed to get file aspect ration. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	processedFilePath, err := processVideoForFastStart(temp.Name())
	if err != nil {
		log.Printf("Failed to process file for fast start optimization. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	processedFile, err := os.Open(processedFilePath)
	if err != nil {
		log.Printf("Failed to open processed file for fast start optimization. Err: %s", err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	defer processedFile.Close()

	videoStoreKeyBytes := make([]byte, 32)
	rand.Read(videoStoreKeyBytes)
	videoStoreKey := ratio + "/" + hex.EncodeToString(videoStoreKeyBytes) + ".mp4"
	objectParams := s3.PutObjectInput{
		Key:         &videoStoreKey,
		Bucket:      &cfg.s3Bucket,
		ContentType: &mediatype,
		Body:        processedFile,
	}

	_, err = cfg.s3Client.PutObject(r.Context(), &objectParams)
	if err != nil {
		log.Printf(`Failed to put temp file "%s" to s3 bucket "%s".  Err: %s`, videoStoreKey, cfg.s3Bucket, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	updatedVideo := storedVideo
	updatedVideo.UpdatedAt = time.Now()

	url_key_pair := fmt.Sprintf(`%s,%s`, cfg.s3Bucket, videoStoreKey)
	updatedVideo.VideoURL = &url_key_pair

	err = cfg.db.UpdateVideo(updatedVideo)
	if err != nil {
		log.Printf(`Failed to put video resource.  Err: %s`, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	preSignedVideo, err := cfg.dbVideoToSignedVideo(updatedVideo)
	if err != nil {
		log.Printf(`Failed to get presigned video url for updated resource.  Err: %s`, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	respondWithJSON(w, http.StatusOK, preSignedVideo)
}

func getVideoAspectRatio(filePath string) (string, error) {
	type parameters struct {
		Streams []struct {
			Width  int `json:"width,omitempty"`
			Height int `json:"height,omitempty"`
		} `json:"streams"`
	}

	cmd := exec.Command(
		"ffprobe",
		"-v", "error",
		"-print_format", "json",
		"-show_streams",
		filePath,
	)
	var out bytes.Buffer
	cmd.Stdout = &out

	err := cmd.Run()
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(out.Bytes()))
	params := parameters{}
	err = decoder.Decode(&params)
	if err != nil {
		return "", fmt.Errorf("Couldn't decode parameters. Err: %s", err.Error())
	}
	if len(params.Streams) < 1 {
		return "", fmt.Errorf("Failed to decode parameters, expected 1 or more streams")
	}
	if params.Streams[0].Height <= 0 {
		return "", fmt.Errorf("Failed to decode parameters, invalid height value on streams[0], expected value > 0, but got: %d", params.Streams[0].Height)
	}
	if params.Streams[0].Width <= 0 {
		return "", fmt.Errorf("Failed to decode parameters, invalid width value on streams[0], expected value > 0, but got: %d", params.Streams[0].Width)
	}

	const (
		aspectTolerance = 0.1
		landscapeRatio  = 16.0 / 9.0
		portraitRatio   = 9.0 / 16.0
	)

	width := params.Streams[0].Width
	height := params.Streams[0].Height
	if width <= 0 || height <= 0 {
		return "other", nil
	}

	ratio := float64(width) / float64(height)

	if math.Abs(ratio-landscapeRatio) <= aspectTolerance {
		return "landscape", nil
	}
	if math.Abs(ratio-portraitRatio) <= aspectTolerance {
		return "portrait", nil
	}
	return "other", nil

}

func processVideoForFastStart(filePath string) (string, error) {
	new_path := filePath + ".processing"
	cmd := exec.Command(
		"ffmpeg",
		"-i", filePath,
		"-c", "copy",
		"-movflags", "faststart",
		"-f", "mp4",
		new_path,
	)
	err := cmd.Run()
	if err != nil {
		return "", err
	}
	return new_path, nil
}
