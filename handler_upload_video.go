package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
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
	videoStoreKeyBytes := make([]byte, 32)
	rand.Read(videoStoreKeyBytes)
	videoStoreKey := hex.EncodeToString(videoStoreKeyBytes) + ".mp4"
	objectParams := s3.PutObjectInput{
		Key:         &videoStoreKey,
		Bucket:      &cfg.s3Bucket,
		ContentType: &mediatype,
		Body:        temp,
	}

	_, err = cfg.s3Client.PutObject(r.Context(), &objectParams)
	if err != nil {
		log.Printf(`Failed to put temp file "%s" to s3 bucket "%s".  Err: %s`, videoStoreKey, cfg.s3Bucket, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}
	updatedVideo := storedVideo
	updatedVideo.UpdatedAt = time.Now()

	url := fmt.Sprintf(`https://%s.s3.%s.amazonaws.com/%s`, cfg.s3Bucket, cfg.s3Region, videoStoreKey)
	updatedVideo.VideoURL = &url

	err = cfg.db.UpdateVideo(updatedVideo)
	if err != nil {
		log.Printf(`Failed to put video resource.  Err: %s`, err.Error())
		respondWithError(w, http.StatusInternalServerError, "Something went wrong", err)
		return
	}

	respondWithJSON(w, http.StatusOK, updatedVideo)
}
