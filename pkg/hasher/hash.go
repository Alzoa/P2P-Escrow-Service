package hasher

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

var ErrPassIncorrect = errors.New("password incorrect")

type Hasher struct {
	cost int
}

func NewHasher(cost int) *Hasher {
	if cost < bcrypt.MinCost || cost > bcrypt.MaxCost {
		return &Hasher{
			cost: bcrypt.DefaultCost,
		}
	}
	return &Hasher{
		cost: cost,
	}
}

func (h *Hasher) GeneratePasswordHash(password string) (string, error) {
	passToByte := []byte(password)

	hashPassInBytes, err := bcrypt.GenerateFromPassword(passToByte, h.cost)
	if err != nil {
		return "", fmt.Errorf("error generate password: %w", err)
	}
	passToString := string(hashPassInBytes)
	return passToString, nil
}

func (h *Hasher) PasswordCheck(hashPass string, pass string) error {
	if err := bcrypt.CompareHashAndPassword([]byte(hashPass), []byte(pass)); err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return ErrPassIncorrect
		}
		return fmt.Errorf("error in password check: %w", err)
	}
	return nil
}
